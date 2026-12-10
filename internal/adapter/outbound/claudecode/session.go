package claudecode

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type session struct {
	process       port.Process
	workspaceRoot string
	events        chan domain.AgentEvent
	done          chan struct{}
	exitErr       error
	// outputEnded closes when claude's stdout ends, so no answer comes any more.
	outputEnded chan struct{}

	writeMutex sync.Mutex
	closeOnce  sync.Once

	pendingMutex sync.Mutex
	// pendingInputs keeps each open permission request's tool input, which
	// an allow has to send back.
	pendingInputs map[string]map[string]any

	requestCounter atomic.Int64

	waitingMutex sync.Mutex
	// waiting holds a channel for each control request awaiting its answer.
	waiting map[string]chan controlAnswer

	reviewMutex sync.Mutex
	// reviewCalls holds the JSON-RPC id of each review tool call awaiting
	// its answer, by the call's control request.
	reviewCalls map[string]json.RawMessage

	// modelsMutex keeps a second caller from initializing again while the
	// first waits; models is nil until claude listed them.
	modelsMutex sync.Mutex
	models      []domain.AgentModel
}

func startSession(process port.Process, workspaceRoot string) *session {
	session := &session{
		workspaceRoot: workspaceRoot,
		process:       process,
		events:        make(chan domain.AgentEvent),
		done:          make(chan struct{}),
		outputEnded:   make(chan struct{}),
		pendingInputs: map[string]map[string]any{},
		waiting:       map[string]chan controlAnswer{},
		reviewCalls:   map[string]json.RawMessage{},
	}
	go session.run()
	return session
}

func (session *session) Events() <-chan domain.AgentEvent {
	return session.events
}

func (session *session) run() {
	defer close(session.done)
	defer close(session.events)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		scanner := bufio.NewScanner(session.process.Stderr())
		for scanner.Scan() {
			session.events <- domain.AgentWarning{Text: scanner.Text()}
		}
		// A line beyond the scanner's limit stops it; claude must not block
		// on a full stderr pipe.
		_, _ = io.Copy(io.Discard, session.process.Stderr())
	}()
	session.readStdout()
	close(session.outputEnded)
	<-stderrDone
	session.exitErr = session.process.Wait()
	session.events <- domain.AgentExited{Err: session.exitErr}
}

// readStdout uses a bufio.Reader, as lines such as tool results can exceed
// any fixed scanner buffer.
func (session *session) readStdout() {
	reader := bufio.NewReader(session.process.Stdout())
	decoder := decoder{workspaceRoot: session.workspaceRoot, answered: session.answered, reviewCalled: session.reviewCalled}
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 1 {
			session.handleLine(&decoder, line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				session.events <- domain.AgentWarning{Text: "reading agent output: " + err.Error()}
			}
			return
		}
	}
}

func (session *session) handleLine(decoder *decoder, line []byte) {
	events, reply, err := decoder.decode(line)
	if err != nil {
		session.events <- domain.AgentWarning{Text: err.Error()}
		return
	}
	if reply != nil {
		if err := session.write(reply); err != nil {
			session.events <- domain.AgentWarning{Text: "answering the agent: " + err.Error()}
		}
	}
	for _, event := range events {
		if request, ok := event.(domain.PermissionRequested); ok {
			session.pendingMutex.Lock()
			session.pendingInputs[request.RequestID] = request.Input
			session.pendingMutex.Unlock()
		}
		session.events <- event
	}
}

func (session *session) Send(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return session.write(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
	})
}

func (session *session) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return session.write(map[string]any{
		"type":       "control_request",
		"request_id": session.nextRequestID(),
		"request":    map[string]any{"subtype": "interrupt"},
	})
}

func (session *session) nextRequestID() string {
	return "butterbot-" + strconv.FormatInt(session.requestCounter.Add(1), 10)
}

// Models asks claude once, by the initialize request its SDKs send at the
// start; claude answers it at any time.
func (session *session) Models(ctx context.Context) ([]domain.AgentModel, error) {
	session.modelsMutex.Lock()
	defer session.modelsMutex.Unlock()
	if session.models != nil {
		return slices.Clone(session.models), nil
	}
	answer, err := session.request(ctx, map[string]any{"subtype": "initialize"})
	if err != nil {
		return nil, fmt.Errorf("listing the models: %w", err)
	}
	var initialized struct {
		Models []struct {
			Value         string `json:"value"`
			ResolvedModel string `json:"resolvedModel"`
			DisplayName   string `json:"displayName"`
			Description   string `json:"description"`
		} `json:"models"`
	}
	if err := json.Unmarshal(answer, &initialized); err != nil {
		return nil, fmt.Errorf("listing the models: %w", err)
	}
	models := make([]domain.AgentModel, 0, len(initialized.Models))
	for _, listed := range initialized.Models {
		models = append(models, domain.AgentModel{
			ID:          listed.Value,
			Resolved:    listed.ResolvedModel,
			Name:        cmp.Or(listed.DisplayName, listed.Value),
			Description: listed.Description,
		})
	}
	session.models = models
	return slices.Clone(models), nil
}

func (session *session) SetModel(ctx context.Context, model string) (string, error) {
	answer, err := session.request(ctx, map[string]any{"subtype": "set_model", "model": model})
	if err != nil {
		return "", err
	}
	var changed struct {
		Model string `json:"model"`
	}
	if len(answer) > 0 {
		if err := json.Unmarshal(answer, &changed); err != nil {
			return "", fmt.Errorf("setting the model: %w", err)
		}
	}
	return changed.Model, nil
}

// MCPServers asks anew each time: servers claude still connects to are
// "pending" and list their tools only once connected.
func (session *session) MCPServers(ctx context.Context) ([]domain.MCPServer, error) {
	answer, err := session.request(ctx, map[string]any{"subtype": "mcp_status"})
	if err != nil {
		return nil, fmt.Errorf("listing the MCP servers: %w", err)
	}
	var status struct {
		MCPServers []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Error      string `json:"error"`
			Transport  string `json:"transport"`
			Scope      string `json:"scope"`
			ServerInfo struct {
				Version string `json:"version"`
			} `json:"serverInfo"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(answer, &status); err != nil {
		return nil, fmt.Errorf("listing the MCP servers: %w", err)
	}
	servers := make([]domain.MCPServer, 0, len(status.MCPServers))
	for _, listed := range status.MCPServers {
		server := domain.MCPServer{
			Name:      listed.Name,
			Status:    domain.MCPStatus(listed.Status),
			Scope:     listed.Scope,
			Transport: listed.Transport,
			Version:   listed.ServerInfo.Version,
			Error:     listed.Error,
		}
		for _, tool := range listed.Tools {
			server.Tools = append(server.Tools, tool.Name)
		}
		servers = append(servers, server)
	}
	return servers, nil
}

// ReconnectMCPServer also connects a server claude has not known yet, if
// its configuration names it.
func (session *session) ReconnectMCPServer(ctx context.Context, name string) error {
	_, err := session.request(ctx, map[string]any{"subtype": "mcp_reconnect", "serverName": name})
	return err
}

// SignInMCPServer: for an OAuth server claude listens for the browser's
// redirect on localhost; a claude.ai connector is signed in to on claude.ai,
// which claude hears nothing of.
func (session *session) SignInMCPServer(ctx context.Context, name string) (domain.MCPSignIn, error) {
	answer, err := session.request(ctx, map[string]any{"subtype": "mcp_authenticate", "serverName": name})
	if err != nil {
		return domain.MCPSignIn{}, err
	}
	var started struct {
		AuthURL            string `json:"authUrl"`
		RequiresUserAction bool   `json:"requiresUserAction"`
		CallbackExpected   bool   `json:"callbackExpected"`
	}
	if err := json.Unmarshal(answer, &started); err != nil {
		return domain.MCPSignIn{}, fmt.Errorf("signing in: %w", err)
	}
	if !started.RequiresUserAction || started.AuthURL == "" {
		return domain.MCPSignIn{}, nil
	}
	return domain.MCPSignIn{URL: started.AuthURL, AwaitsRedirect: started.CallbackExpected}, nil
}

func (session *session) FinishMCPSignIn(ctx context.Context, name, redirectURL string) error {
	_, err := session.request(ctx, map[string]any{"subtype": "mcp_oauth_callback_url", "serverName": name, "callbackUrl": redirectURL})
	return err
}

// request sends a control request and waits for claude's answer to it.
func (session *session) request(ctx context.Context, request map[string]any) (json.RawMessage, error) {
	requestID := session.nextRequestID()
	answers := make(chan controlAnswer, 1)
	session.waitingMutex.Lock()
	session.waiting[requestID] = answers
	session.waitingMutex.Unlock()
	defer func() {
		session.waitingMutex.Lock()
		delete(session.waiting, requestID)
		session.waitingMutex.Unlock()
	}()
	if err := session.write(map[string]any{"type": "control_request", "request_id": requestID, "request": request}); err != nil {
		return nil, err
	}
	select {
	case answer := <-answers:
		if answer.Subtype != "success" {
			return nil, errors.New(cmp.Or(answer.Error, "the agent refused the request"))
		}
		return answer.Response, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-session.outputEnded:
		return nil, errors.New("the agent stopped")
	}
}

func (session *session) answered(answer controlAnswer) {
	session.waitingMutex.Lock()
	answers, waiting := session.waiting[answer.RequestID]
	session.waitingMutex.Unlock()
	if waiting {
		select {
		case answers <- answer:
		default:
		}
	}
}

func (session *session) AnswerPermission(ctx context.Context, requestID string, decision domain.PermissionDecision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	session.pendingMutex.Lock()
	input, pending := session.pendingInputs[requestID]
	delete(session.pendingInputs, requestID)
	session.pendingMutex.Unlock()
	if !pending {
		return fmt.Errorf("no open permission request %q", requestID)
	}
	if decision.Allow && decision.Answers != nil {
		input = answeredInput(input, decision.Answers)
	}
	response := map[string]any{"behavior": "allow", "updatedInput": input}
	if !decision.Allow {
		reason := decision.Reason
		if reason == "" {
			reason = "The user denied this tool use."
		}
		response = map[string]any{"behavior": "deny", "message": reason}
	}
	return session.write(controlSuccess(requestID, response))
}

func (session *session) reviewCalled(requestID string, rpcID json.RawMessage) {
	session.reviewMutex.Lock()
	session.reviewCalls[requestID] = rpcID
	session.reviewMutex.Unlock()
}

func (session *session) AnswerReviewTool(ctx context.Context, callID string, answer domain.ReviewToolAnswer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	session.reviewMutex.Lock()
	rpcID, pending := session.reviewCalls[callID]
	delete(session.reviewCalls, callID)
	session.reviewMutex.Unlock()
	if !pending {
		return fmt.Errorf("no open review tool call %q", callID)
	}
	return session.write(mcpAnswer(callID, toolCallAnswer(rpcID, answer)))
}

// Close ends claude's input, so it exits after the current turn, and drains
// the events nobody reads any more.
func (session *session) Close() error {
	session.closeOnce.Do(func() {
		session.writeMutex.Lock()
		_ = session.process.Stdin().Close()
		session.writeMutex.Unlock()
	})
	for range session.events {
	}
	<-session.done
	return session.exitErr
}

func (session *session) Kill() error {
	return session.process.Kill()
}

func (session *session) write(value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	session.writeMutex.Lock()
	defer session.writeMutex.Unlock()
	_, err = session.process.Stdin().Write(append(encoded, '\n'))
	return err
}
