package properties

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	gp "gode/pkg/godeplugin"
)

type snapshot struct {
	*strings.Reader
	sum string
}

func (s snapshot) SHA256() string { return s.sum }

func openFixture(t *testing.T, src string) (gp.Session, gp.State) {
	t.Helper()
	doc, state, err := (Provider{}).Open(t.Context(), gp.OpenRequest{Mode: "edit", Source: &gp.Source{Name: "app.properties", Kind: "text"}}, snapshot{strings.NewReader(src), fmt.Sprintf("%x", sha256.Sum256([]byte(src)))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { doc.Close(context.Background()) })
	return doc, state
}

func TestPropertiesRoundTripAndBranchHistory(t *testing.T) {
	const src = "\ufeff# 保留注释\r\n  name\\:key :  \\u4E2D\\u6587\r\nflag=true\nkey=one\r\nkey=two\r\nbare"
	s, state := openFixture(t, src)
	initial := state.StateID
	write := func(want string) {
		t.Helper()
		var out bytes.Buffer
		if err := s.(gp.FileWriter).Serialize(t.Context(), state.Revision, &out); err != nil || out.String() != want {
			t.Fatalf("serialized %q want %q, err=%v", out.String(), want, err)
		}
	}
	change := func(typ, node, body string) {
		t.Helper()
		e, err := s.Event(t.Context(), gp.EventRequest{ViewID: "left", ViewVersion: 1, BaseRevision: state.Revision, NodeID: node, Type: typ, Payload: json.RawMessage(body)})
		if err != nil || e.Revision != state.Revision+1 {
			t.Fatalf("event %s: %v, %+v", typ, err, e)
		}
		state = e.State
	}
	v, err := s.View(t.Context(), gp.ViewRequest{ViewID: "left"})
	if err != nil {
		t.Fatal(err)
	}
	if err := gp.ValidateView(v); err != nil {
		t.Fatal(err)
	}
	write(src)
	change("change", "field-3", `{"value":" changed\\path"}`)
	edited := state.StateID
	write(strings.Replace(src, "two", "\\ changed\\\\path", 1))
	change("undo", "", "")
	if state.StateID != initial || !state.CanRedo {
		t.Fatal("undo lost original state")
	}
	write(src)
	change("redo", "", "")
	if state.StateID != edited {
		t.Fatal("redo lost history identity")
	}
	change("undo", "", "")
	change("change", "field-1", `{"value":false}`)
	if state.CanRedo || state.StateID == edited {
		t.Fatal("branched history reused old state")
	}
	write(strings.Replace(src, "flag=true", "flag=false", 1))
	change("change", "field-4", `{"value":"filled"}`)
	write(strings.Replace(src, "flag=true", "flag=false", 1) + "=filled")
}

func TestPropertiesIndependentTabsAndValidation(t *testing.T) {
	s, st := openFixture(t, "# @choices dev|prod\nserver.mode=dev\ncache.enabled=false\n")
	view := func(id string) gp.ViewResult {
		t.Helper()
		v, err := s.View(t.Context(), gp.ViewRequest{ViewID: id})
		if err != nil {
			t.Fatal(err)
		}
		if err = gp.ValidateView(v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	a, b := view("a"), view("b")
	res, err := s.Event(t.Context(), gp.EventRequest{ViewID: "a", NodeID: "groups", Type: "select", Payload: json.RawMessage(`{"id":"g1"}`)})
	if err != nil || res.State != st || res.ViewVersion <= a.ViewVersion {
		t.Fatalf("tab change: %+v %v", res, err)
	}
	if view("b").ViewVersion != b.ViewVersion || view("a").ViewVersion == b.ViewVersion {
		t.Fatal("view state leaked")
	}
	_, err = s.Event(t.Context(), gp.EventRequest{ViewID: "b", NodeID: "field-0", Type: "change", Payload: json.RawMessage(`{"value":"bad"}`)})
	var rpc *gp.RPCError
	if !errors.As(err, &rpc) || rpc.Code != gp.CodeValidation {
		t.Fatalf("accepted invalid choice: %v", err)
	}
}

func TestPropertiesUnsupportedPreservesSource(t *testing.T) {
	for _, src := range []string{"line=one\\\n  two\n", "a=\\uZZZZ", "a=\\uDEAD", "=no key\n"} {
		_, _, err := (Provider{}).Open(t.Context(), gp.OpenRequest{Mode: "edit", Source: &gp.Source{Name: "sample.properties", Kind: "text"}}, snapshot{strings.NewReader(src), ""})
		var rpc *gp.RPCError
		if !errors.As(err, &rpc) || rpc.Code != gp.CodeUnsupported {
			t.Fatalf("%q: %v", src, err)
		}
	}
}

func TestPropertiesWhitespaceDelimiterAndReopen(t *testing.T) {
	for _, v := range []string{"=new", ":new", " leading", " \t ", "42", "path\\dir", "✅"} {
		doc, _ := openFixture(t, "key   original\r\nother=untouched")
		b, _ := json.Marshal(map[string]any{"value": v})
		result, err := doc.Event(t.Context(), gp.EventRequest{Type: "change", NodeID: "field-0", Payload: b})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err = doc.(gp.FileWriter).Serialize(t.Context(), result.Revision, &out); err != nil {
			t.Fatal(err)
		}
		reopened, _ := openFixture(t, out.String())
		got := reopened.(*document).fields[0].value
		if got != v {
			t.Errorf("wanted %q after reopening %q, got %q", v, out.String(), got)
		}
	}
}

func TestPropertiesRejectsOversizedEditAtomically(t *testing.T) {
	doc, st := openFixture(t, "key=old\n")
	params, _ := json.Marshal(map[string]any{"value": strings.Repeat("x", gp.MaxViewBytes-50)})
	_, err := doc.Event(t.Context(), gp.EventRequest{Type: "change", NodeID: "field-0", Payload: params})
	if err == nil || doc.(*document).state() != st {
		t.Fatal("oversized value mutated model")
	}
	var out bytes.Buffer
	if err = doc.(gp.FileWriter).Serialize(t.Context(), st.Revision, &out); err != nil || out.String() != "key=old\n" {
		t.Fatal("invalid edit broke serialization")
	}
}

func TestPropertiesBoundedHistoryPreservesFrontier(t *testing.T) {
	doc, initial := openFixture(t, "key=old\n")
	d := doc.(*document)
	for i := range 400 {
		_, err := doc.Event(t.Context(), gp.EventRequest{Type: "change", NodeID: "field-0", Payload: json.RawMessage(fmt.Sprintf(`{"value":"number-%d"}`, i))})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(d.history) >= 400 {
		t.Fatal("unbounded edit history")
	}
	for d.state().CanUndo {
		if _, err := doc.Event(t.Context(), gp.EventRequest{Type: "undo"}); err != nil {
			t.Fatal(err)
		}
	}
	if d.state().StateID == initial.StateID || d.fields[0].value == "old" {
		t.Fatal("history limit incorrectly marked document clean")
	}
}
