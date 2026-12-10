package dap

import (
	"context"
	"encoding/json"
	"testing"
)

func TestEvaluateClipboardAndVariableEvaluateName(t *testing.T) {
	c, _ := newFakeClient(t, LaunchConfig{Mode: "debug", Program: "."}, false, nil, func(f *fakeDAP, req dapMessage) {
		switch req.Command {
		case "evaluate":
			var args struct {
				Expression string `json:"expression"`
				Context    string `json:"context"`
				FrameID    int    `json:"frameId"`
			}
			_ = json.Unmarshal(req.Arguments, &args)
			if args.Context != "clipboard" {
				t.Errorf("evaluate context = %q, want clipboard", args.Context)
			}
			f.reply(req, true, map[string]any{
				"result": `"full-untruncated-payload-value"`,
				"type":   "string",
			})
		case "variables":
			f.reply(req, true, map[string]any{
				"variables": []map[string]any{
					{
						"name":               "Payload",
						"value":              `"full-untrun...+20 more"`,
						"type":               "string",
						"evaluateName":       "req.Payload",
						"variablesReference": 0,
					},
				},
			})
		default:
			f.reply(req, true, nil)
		}
	})
	defer func() { _ = c.Close() }()

	vars, err := c.ExpandVariable(context.Background(), 7)
	if err != nil {
		t.Fatalf("ExpandVariable: %v", err)
	}
	if len(vars) != 1 || vars[0].EvaluateName != "req.Payload" {
		t.Fatalf("vars = %+v, want EvaluateName=req.Payload", vars)
	}

	val, typ, err := c.EvaluateClipboard(context.Background(), "req.Payload", 1001)
	if err != nil {
		t.Fatalf("EvaluateClipboard: %v", err)
	}
	if val != `"full-untruncated-payload-value"` || typ != "string" {
		t.Fatalf("EvaluateClipboard = (%q, %q)", val, typ)
	}
}
