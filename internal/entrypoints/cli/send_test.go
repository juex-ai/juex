package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/juex-ai/juex/internal/framework/endpoint"
	"github.com/spf13/cobra"
)

func TestWaitForInputFiltersOtherTurnsAndReportsTerminalJSON(t *testing.T) {
	client, closeClient := newSendStreamTestClient(t, []string{
		`{"id":"other","type":"turn.completed","turn_id":"turn-other"}`,
		`{"id":"delta","type":"llm.output_delta","turn_id":"turn-1","payload":{"text":"done"}}`,
		`{"id":"reply","type":"llm.responded","turn_id":"turn-1","payload":{"text":"done"}}`,
		`{"id":"terminal","type":"turn.completed","turn_id":"turn-1"}`,
	})
	defer closeClient()
	cmd, output := sendWaitTestCommand()
	receipt := sendReceipt{ThreadID: "0", InputID: "input-1", TurnID: "turn-1", Cursor: "cursor-1"}
	if err := waitForInput(cmd, client, receipt, true); err != nil {
		t.Fatal(err)
	}
	got := output.String()
	if strings.Count(got, "\n") != 4 || strings.Contains(got, "turn-other") ||
		!strings.Contains(got, `"type":"llm.output_delta"`) || !strings.Contains(got, `"type":"llm.responded"`) ||
		!strings.Contains(got, `"type":"input.terminal"`) || !strings.Contains(got, `"state":"succeeded"`) {
		t.Fatalf("wait output = %q", got)
	}
}

func TestWaitForInputRendersEachReplyOnce(t *testing.T) {
	tests := []struct {
		name   string
		events []string
		want   string
	}{
		{
			name: "non-streaming or replay",
			events: []string{
				`{"type":"llm.responded","turn_id":"other","payload":{"text":"unrelated"}}`,
				`{"type":"llm.responded","turn_id":"t","payload":{"text":"第一行\n第二行","thinking":"hidden"}}`,
			},
			want: "第一行\n第二行\n",
		},
		{
			name: "streamed text then a non-streaming reply after tools",
			events: []string{
				`{"type":"llm.output_delta","turn_id":"t","payload":{"kind":"text","text":"one"}}`,
				`{"type":"llm.output_delta","turn_id":"t","payload":{"kind":"text","text":" two\n"}}`,
				`{"type":"llm.responded","turn_id":"t","payload":{"text":"one two\n"}}`,
				`{"type":"tool.completed","turn_id":"t"}`,
				`{"type":"llm.requested","turn_id":"t"}`,
				`{"type":"llm.responded","turn_id":"t","payload":{"text":"done"}}`,
			},
			want: "one two\n[tool.completed]\ndone\n",
		},
		{
			name: "reasoning and empty deltas do not replace the answer",
			events: []string{
				`{"type":"llm.output_delta","turn_id":"t","payload":{"kind":"reasoning","text":"thinking\n"}}`,
				`{"type":"llm.output_delta","turn_id":"t","payload":{"kind":"text","text":""}}`,
				`{"type":"llm.responded","turn_id":"t","payload":{"text":"answer"}}`,
			},
			want: "thinking\nanswer\n",
		},
		{
			name: "retry after a partial stream",
			events: []string{
				`{"type":"llm.output_delta","turn_id":"t","payload":{"kind":"text","text":"partial\n"}}`,
				`{"type":"llm.retry","turn_id":"t","payload":{"will_retry":true}}`,
				`{"type":"llm.responded","turn_id":"t","payload":{"text":"recovered"}}`,
			},
			want: "partial\n[llm.retry]\nrecovered\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, closeClient := newSendStreamTestClient(t, append(test.events, `{"type":"turn.completed","turn_id":"t"}`))
			defer closeClient()
			cmd, output := sendWaitTestCommand()
			if err := waitForInput(cmd, client, sendReceipt{ThreadID: "0", TurnID: "t"}, false); err != nil {
				t.Fatal(err)
			}
			if got := output.String(); got != test.want {
				t.Fatalf("wait output = %q, want %q", got, test.want)
			}
		})
	}
}

func TestWaitForInputFollowsQueuedPromotion(t *testing.T) {
	client, closeClient := newSendStreamTestClient(t, []string{
		`{"id":"promoted","type":"pending_input.promoted","turn_id":"turn-2","payload":{"input_ids":["input-2"]}}`,
		`{"id":"terminal","type":"turn.completed","turn_id":"turn-2"}`,
	})
	defer closeClient()
	cmd, _ := sendWaitTestCommand()
	if err := waitForInput(cmd, client, sendReceipt{ThreadID: "0", InputID: "input-2"}, false); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForInputFollowsInputDrainedIntoActiveTurn(t *testing.T) {
	client, closeClient := newSendStreamTestClient(t, []string{
		`{"id":"draining","type":"pending_input.draining","turn_id":"turn-1","payload":{"input_ids":["input-2"],"count":1}}`,
		`{"id":"terminal","type":"turn.completed","turn_id":"turn-1"}`,
	})
	defer closeClient()
	cmd, _ := sendWaitTestCommand()
	if err := waitForInput(cmd, client, sendReceipt{ThreadID: "0", InputID: "input-2"}, false); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForInputReturnsFailureForCancellationAndPrematureEOF(t *testing.T) {
	tests := []struct {
		name   string
		events []string
		want   string
	}{
		{name: "cancelled", events: []string{`{"type":"turn.cancelled","turn_id":"turn-1"}`}, want: "was cancelled"},
		{name: "premature eof", events: []string{`{"type":"llm.output_delta","turn_id":"turn-1","payload":{"text":"partial"}}`}, want: "closed before"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, closeClient := newSendStreamTestClient(t, test.events)
			defer closeClient()
			cmd, _ := sendWaitTestCommand()
			err := waitForInput(cmd, client, sendReceipt{ThreadID: "0", InputID: "input-1", TurnID: "turn-1"}, false)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("wait error = %v, want %q", err, test.want)
			}
		})
	}
}

func sendWaitTestCommand() (*cobra.Command, *bytes.Buffer) {
	output := &bytes.Buffer{}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(output)
	cmd.SetErr(output)
	return cmd, output
}

func newSendStreamTestClient(t *testing.T, events []string) (*agentClient, func()) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/threads/0/events" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	target, err := endpoint.Parse(strings.Replace(server.URL, "http://", "tcp://", 1))
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	transport := target.NewTransport()
	client := &agentClient{target: target, client: &http.Client{Transport: transport}}
	return client, func() {
		transport.CloseIdleConnections()
		server.Close()
	}
}
