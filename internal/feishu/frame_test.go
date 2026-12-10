package feishu

import (
	"bytes"
	"encoding/hex"
	"reflect"
	"testing"
)

// Golden frames were produced by github.com/larksuite/oapi-sdk-go/v3@v3.14.0 ws.Frame.Marshal
// in a separate module, so that this one does not depend on the SDK.
var goldenFrames = []struct {
	name  string
	hex   string
	frame Frame
}{
	{"ping", "08001000182a20002a0c0a0474797065120470696e6732003a004a00",
		Frame{Service: 42, Method: methodControl, Headers: []Header{{"type", "ping"}}}},
	{"empty", "080010001800200032003a004a00", Frame{}},
	{"event", "080710ac02182a20012a0d0a047479706512056576656e742a130a0a6d6573736167655f696412056d73672d312a080a0373756d1201312a080a037365711201302a0f0a0874726163655f69641203742d3132003a0042107b22736368656d61223a22322e30227d4a076c6f672d6e6577",
		Frame{SeqID: 7, LogID: 300, Service: 42, Method: methodData,
			Headers: []Header{{"type", "event"}, {"message_id", "msg-1"}, {"sum", "1"}, {"seq", "0"}, {"trace_id", "t-1"}},
			Payload: []byte(`{"schema":"2.0"}`), LogIDNew: "log-new"}},
	{"response", "080710ac02182a20012a0d0a047479706512056576656e742a0b0a0662697a5f727412013332003a0042277b22636f6465223a3230302c2268656164657273223a6e756c6c2c2264617461223a6e756c6c7d4a00",
		Frame{SeqID: 7, LogID: 300, Service: 42, Method: methodData, Headers: []Header{{"type", "event"}, {"biz_rt", "3"}},
			Payload: []byte(`{"code":200,"headers":null,"data":null}`)}},
	{"pong", "08001000182a20002a0c0a04747970651204706f6e6732003a0042137b2250696e67496e74657276616c223a39307d4a00",
		Frame{Service: 42, Headers: []Header{{"type", "pong"}}, Payload: []byte(`{"PingInterval":90}`)}},
	{"big", "08858080808080808080011080808080802018ffffffffffffffffff0120013204677a69703a046a736f6e4a00",
		Frame{SeqID: 1<<63 + 5, LogID: 1 << 40, Service: -1, Method: methodData, PayloadEncoding: "gzip", PayloadType: "json"}},
}

func TestFrameMatchesSDKEncoding(t *testing.T) {
	for _, g := range goldenFrames {
		want, err := hex.DecodeString(g.hex)
		if err != nil {
			t.Fatal(err)
		}
		if got := g.frame.Marshal(); !bytes.Equal(got, want) {
			t.Errorf("%s: Marshal = %x, want %x", g.name, got, want)
		}
		got, err := UnmarshalFrame(want)
		if err != nil {
			t.Fatalf("%s: %v", g.name, err)
		}
		if !reflect.DeepEqual(got, g.frame) {
			t.Errorf("%s: Unmarshal = %+v, want %+v", g.name, got, g.frame)
		}
	}
}

func TestFrameRejectsMalformedInput(t *testing.T) {
	event, _ := hex.DecodeString(goldenFrames[2].hex)
	cases := map[string][]byte{
		"truncated":        event[:len(event)-3],
		"missing method":   {0x08, 0x00, 0x10, 0x00, 0x18, 0x00},
		"overlong varint":  {0x08, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		"oversized length": {0x08, 0x00, 0x10, 0x00, 0x18, 0x00, 0x20, 0x01, 0x42, 0xff, 0xff, 0x03},
		"header lacks key": {0x08, 0x00, 0x10, 0x00, 0x18, 0x00, 0x20, 0x01, 0x2a, 0x03, 0x12, 0x01, 0x61},
		"wrong wire type":  {0x0a, 0x00, 0x10, 0x00, 0x18, 0x00, 0x20, 0x01},
		"group wire type":  {0x08, 0x00, 0x10, 0x00, 0x18, 0x00, 0x20, 0x01, 0x5b},
		"too large":        make([]byte, maxFrame+1),
	}
	for name, input := range cases {
		if _, err := UnmarshalFrame(input); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFrameSkipsUnknownFields(t *testing.T) {
	b := Frame{Method: methodData, Payload: []byte("x")}.Marshal()
	b = append(b, 0x58, 0x05)                   // field 11, varint
	b = append(b, 0x61, 1, 2, 3, 4, 5, 6, 7, 8) // field 12, fixed64
	b = append(b, 0x6a, 0x01, 0x7a)             // field 13, bytes
	f, err := UnmarshalFrame(b)
	if err != nil || string(f.Payload) != "x" || f.Method != methodData {
		t.Fatalf("UnmarshalFrame = %+v, %v", f, err)
	}
}
