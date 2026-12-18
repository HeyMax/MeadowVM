package cloud

import (
	"encoding/json"
	"testing"
)

func TestCreationNetwork(t *testing.T) {
	for input, want := range map[string]string{"": "nat", "isolated": "isolated", "nat": "nat", "unknown": "", "bridged": ""} {
		n, e := CreationNetwork(input)
		if n != want || (want == "") != (e != nil) {
			t.Fatalf("%s got %s %v", input, n, e)
		}
	}
	var req Request
	if e := json.Unmarshal([]byte(`{"network":"isolated"}`), &req); e != nil || req.InitialNetwork != "isolated" {
		t.Fatal(req, e)
	}
	for _, network := range []string{"isolated", "nat"} {
		b, e := json.Marshal(Instance{Network: network, Request: req})
		if e != nil {
			t.Fatal(e)
		}
		var got Instance
		if e := json.Unmarshal(b, &got); e != nil || got.Network != network || got.InitialNetwork != "" {
			t.Fatal(got, e)
		}
	}
}
