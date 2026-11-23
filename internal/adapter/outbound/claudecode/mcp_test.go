package claudecode

import (
	"context"
	"slices"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestSessionListsMCPServersEachTime(t *testing.T) {
	process := newFakeProcess()
	sent := make(chan map[string]any, 8)
	go process.exitOnStdinClose(sent)
	session := startSession(process, "")
	ctx := context.Background()

	type listed struct {
		servers []domain.MCPServer
		err     error
	}
	results := make(chan listed, 1)
	list := func() {
		go func() {
			servers, err := session.MCPServers(ctx)
			results <- listed{servers, err}
		}()
	}

	list()
	requestID := answerRequest(t, sent, "mcp_status")
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+requestID+`","response":{"mcpServers":[`+
		`{"name":"forgejo","status":"connected","serverInfo":{"name":"forgejo-mcp","version":"2.1.0"},"config":{"type":"stdio","command":"forgejo-mcp"},"transport":"stdio","scope":"project","source":"project","tools":[{"name":"create_issue"},{"name":"list_repo_issues"}]},`+
		`{"name":"sentry","status":"needs-auth","transport":"http","urlHost":"mcp.sentry.dev","scope":"user","source":"user"},`+
		`{"name":"broken","status":"failed","error":"ENOENT: no such file or directory","transport":"stdio","scope":"dynamic","source":"dynamic"}]}}}`)
	result := <-results
	if result.err != nil || len(result.servers) != 3 {
		t.Fatalf("servers %+v, %v", result.servers, result.err)
	}
	forgejo := result.servers[0]
	if forgejo.Name != "forgejo" || forgejo.Status != domain.MCPConnected || forgejo.Scope != "project" || forgejo.Transport != "stdio" ||
		forgejo.Version != "2.1.0" || !slices.Equal(forgejo.Tools, []string{"create_issue", "list_repo_issues"}) {
		t.Errorf("forgejo %+v", forgejo)
	}
	if sentry := result.servers[1]; sentry.Status != domain.MCPNeedsAuth || sentry.Tools != nil {
		t.Errorf("sentry %+v", sentry)
	}
	if broken := result.servers[2]; broken.Status != domain.MCPFailed || broken.Error != "ENOENT: no such file or directory" {
		t.Errorf("broken %+v", broken)
	}

	list()
	requestID = answerRequest(t, sent, "mcp_status")
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+requestID+`","response":{"mcpServers":[]}}}`)
	if result := <-results; result.err != nil || len(result.servers) != 0 || result.servers == nil {
		t.Errorf("second listing %+v", result)
	}
	_ = session.Close()
}

func TestSessionSignsInToMCPServers(t *testing.T) {
	process := newFakeProcess()
	sent := make(chan map[string]any, 8)
	go process.exitOnStdinClose(sent)
	session := startSession(process, "")
	ctx := context.Background()

	type started struct {
		signIn domain.MCPSignIn
		err    error
	}
	results := make(chan started, 1)
	signIn := func(name string) string {
		go func() {
			signIn, err := session.SignInMCPServer(ctx, name)
			results <- started{signIn, err}
		}()
		request := nextSent(t, sent)
		if body := request["request"].(map[string]any); body["subtype"] != "mcp_authenticate" || body["serverName"] != name {
			t.Fatalf("sent %v", request)
		}
		return request["request_id"].(string)
	}

	requestID := signIn("sentry")
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+requestID+`","response":{"authUrl":"https://mcp.sentry.dev/oauth/authorize?x=1","requiresUserAction":true,"callbackExpected":true,"redirectScheme":"localhost","state":"s","callbackPort":55624}}}`)
	if result := <-results; result.err != nil || result.signIn != (domain.MCPSignIn{URL: "https://mcp.sentry.dev/oauth/authorize?x=1", AwaitsRedirect: true}) {
		t.Errorf("sentry %+v", result)
	}

	requestID = signIn("claude.ai Notion")
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+requestID+`","response":{"authUrl":"https://claude.ai/start-auth","requiresUserAction":true,"callbackExpected":false}}}`)
	if result := <-results; result.err != nil || result.signIn != (domain.MCPSignIn{URL: "https://claude.ai/start-auth"}) {
		t.Errorf("connector %+v", result)
	}

	requestID = signIn("stored")
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+requestID+`","response":{"requiresUserAction":false,"callbackExpected":false}}}`)
	if result := <-results; result.err != nil || result.signIn != (domain.MCPSignIn{}) {
		t.Errorf("no user action %+v", result)
	}

	finished := make(chan error, 1)
	go func() { finished <- session.FinishMCPSignIn(ctx, "sentry", "http://localhost:55624/callback?code=c&state=s") }()
	request := nextSent(t, sent)
	body := request["request"].(map[string]any)
	if body["subtype"] != "mcp_oauth_callback_url" || body["serverName"] != "sentry" || body["callbackUrl"] != "http://localhost:55624/callback?code=c&state=s" {
		t.Fatalf("sent %v", request)
	}
	process.emit(t, `{"type":"control_response","response":{"subtype":"success","request_id":"`+request["request_id"].(string)+`"}}`)
	if err := <-finished; err != nil {
		t.Error(err)
	}

	reconnected := make(chan error, 1)
	go func() { reconnected <- session.ReconnectMCPServer(ctx, "forgejo") }()
	request = nextSent(t, sent)
	if body := request["request"].(map[string]any); body["subtype"] != "mcp_reconnect" || body["serverName"] != "forgejo" {
		t.Fatalf("sent %v", request)
	}
	process.emit(t, `{"type":"control_response","response":{"subtype":"error","request_id":"`+request["request_id"].(string)+`","error":"Server not found: forgejo"}}`)
	if err := <-reconnected; err == nil || err.Error() != "Server not found: forgejo" {
		t.Errorf("reconnect error %v", err)
	}
	_ = session.Close()
}
