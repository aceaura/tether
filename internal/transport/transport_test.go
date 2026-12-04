package transport_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/transport/wss"
)

var _ transport.Transport = (*wss.Conn)(nil)

func TestEnvelopeJSONRoundTrip(t *testing.T) {
	body, err := json.Marshal(map[string]string{"cmd": "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	want := transport.Envelope{Kind: transport.KindCmd, Body: body}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got transport.Envelope
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Kind != want.Kind || string(got.Body) != string(want.Body) {
		t.Fatalf("round trip mismatch: %+v vs %+v", got, want)
	}
}
