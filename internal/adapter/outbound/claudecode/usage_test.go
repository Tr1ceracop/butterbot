package claudecode

import (
	"reflect"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func decodeLines(t *testing.T, decoder *decoder, lines ...string) []domain.AgentEvent {
	t.Helper()
	var events []domain.AgentEvent
	for _, line := range lines {
		lineEvents, _, err := decoder.decode([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, lineEvents...)
	}
	return events
}

// The lines follow Claude Code 2.1's stream, trimmed to the fields read.
func TestDecodeContextUsagePerAgent(t *testing.T) {
	var decoder decoder
	mainMessage := `{"type":"assistant","parent_tool_use_id":null,"message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":20086,"cache_read_input_tokens":12098,"output_tokens":17}}}`
	subagentMessage := `{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"model":"claude-haiku-5-5","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":4,"cache_creation_input_tokens":12912,"cache_read_input_tokens":8388,"output_tokens":6}}}`
	syntheticMessage := `{"type":"assistant","parent_tool_use_id":null,"message":{"model":"<synthetic>","content":[{"type":"text","text":"stopped"}],"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}}`
	result := `{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-5[1m]":{"contextWindow":1000000},"claude-haiku-5-5":{"contextWindow":200000}}}`

	before := eventsOf[domain.ContextUsed](decodeLines(t, &decoder, mainMessage, mainMessage, subagentMessage, syntheticMessage))
	wantBefore := []domain.ContextUsed{
		{Usage: domain.ContextUsage{UsedTokens: 32186}},
		{ParentToolUseID: "toolu_1", Usage: domain.ContextUsage{UsedTokens: 21304}},
	}
	if !reflect.DeepEqual(before, wantBefore) {
		t.Errorf("before the result %+v, want %+v", before, wantBefore)
	}

	resultEvents := decodeLines(t, &decoder, result)
	wantAfter := []domain.ContextUsed{
		{Usage: domain.ContextUsage{UsedTokens: 32186, WindowTokens: 1000000}},
		{ParentToolUseID: "toolu_1", Usage: domain.ContextUsage{UsedTokens: 21304, WindowTokens: 200000}},
	}
	if after := eventsOf[domain.ContextUsed](resultEvents); !reflect.DeepEqual(after, wantAfter) {
		t.Errorf("at the result %+v, want %+v", after, wantAfter)
	}
	if _, last := resultEvents[len(resultEvents)-1].(domain.TurnEnded); !last {
		t.Errorf("the turn ends before the contexts: %+v", resultEvents)
	}
	if again := eventsOf[domain.ContextUsed](decodeLines(t, &decoder, result, mainMessage)); len(again) != 0 {
		t.Errorf("unchanged contexts reported again: %+v", again)
	}
}

func TestDecodeContextOfUnnamedModelTakesTheOnlyWindow(t *testing.T) {
	var decoder decoder
	events := decodeLines(t, &decoder,
		`{"type":"result","subtype":"success","modelUsage":{"some-model":{"contextWindow":200000}}}`,
		`{"type":"assistant","message":{"model":"other-name","content":[],"usage":{"input_tokens":50000}}}`)
	want := []domain.ContextUsed{{Usage: domain.ContextUsage{UsedTokens: 50000, WindowTokens: 200000}}}
	if got := eventsOf[domain.ContextUsed](events); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestDecodeRateLimits(t *testing.T) {
	var decoder decoder
	unified := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1794774000,"rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":0.01,"resetsAt":1794774000,"status":"allowed"},"seven_day":{"utilization":0.22,"resetsAt":1794974400,"status":"allowed"},"seven_day_opus":{"utilization":0.5}}}}`
	events := eventsOf[domain.RateLimitsReported](decodeLines(t, &decoder, unified, unified))
	want := []domain.RateLimitsReported{{Limits: []domain.RateLimit{
		{Window: 5 * time.Hour, Utilization: 0.01, ResetsAt: time.Unix(1794774000, 0)},
		{Window: 7 * 24 * time.Hour, Utilization: 0.22, ResetsAt: time.Unix(1794974400, 0)},
	}}}
	if !reflect.DeepEqual(events, want) {
		t.Errorf("got %+v, want %+v", events, want)
	}

	single := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"five_hour","utilization":0.4}}`
	events = eventsOf[domain.RateLimitsReported](decodeLines(t, &decoder, single))
	if len(events) != 1 || len(events[0].Limits) != 2 || events[0].Limits[0].Utilization != 0.4 || events[0].Limits[1].Utilization != 0.22 {
		t.Errorf("single window %+v", events)
	}

	// Older versions' events, as in the fixtures, carry no utilization.
	recorded, _ := decodeFixture(t, "turns.jsonl")
	if reported := eventsOf[domain.RateLimitsReported](recorded); len(reported) != 0 {
		t.Errorf("fixture %+v", reported)
	}
}
