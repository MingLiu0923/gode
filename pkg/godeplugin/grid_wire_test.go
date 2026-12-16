package godeplugin

import (
	"encoding/json"
	"os"
	"testing"
)

func TestGridWireRoundTrip(t *testing.T) {
	b, err := os.ReadFile("../../docs/plugin-extension/csv-session.json")
	if err != nil {
		t.Fatal(err)
	}
	var frames []RPCMessage
	if err := json.Unmarshal(b, &frames); err != nil {
		t.Fatal(err)
	}
	if frames[8].Method != MethodSurfaceQuery {
		t.Fatal("expected first grid query")
	}
	checkWireRoundTrip(t, frames[7].Result, &ViewResult{})
	checkWireRoundTrip(t, frames[8].Params, &RangeRequest{})
	checkWireRoundTrip(t, frames[9].Result, &RangeResult{})
	var event EventRequest
	checkWireRoundTrip(t, frames[10].Params, &event)
	checkWireRoundTrip(t, event.Payload, &GridEditPayload{})
	checkWireRoundTrip(t, []byte(`{"columnId":"c","direction":"asc"}`), &GridSort{})
	checkWireRoundTrip(t, []byte(`{"query":""}`), &GridFilter{})
	checkWireRoundTrip(t, []byte(`{"columnId":"c","position":"before","title":"Name"}`), &GridStructure{})
	checkWireRoundTrip(t, []byte(`{"editable":true,"sortColumn":"c","sortDirection":"desc","filter":"Tea"}`), &NodeProps{})
	checkWireRoundTrip(t, []byte(`{"columnId":"c","kind":"formula","value":"=1+1","display":"2","tone":"accent","readOnly":true,"tip":"Sum"}`), &GridCell{})
}
