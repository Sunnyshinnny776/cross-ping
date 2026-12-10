package slack

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestPackets(t *testing.T) {
	testenv.New(t)
	a := Advertisement{ID: strings.Repeat("a", 40), Name: "reviewer", Provider: "claude", Status: "busy", Attachments: true}
	body := "hello <@U2> & 😀\n中文"
	empty := ""
	at := int64(1)
	roster := Packet{Type: "roster", Instance: "550e8400-e29b-41d4-a716-446655440000", At: &at, Sessions: []Advertisement{a}}
	announcement := roster
	announcement.Host = "Studio"
	emptyRoster := roster
	emptyRoster.Sessions = []Advertisement{}
	for _, tt := range []struct {
		user string
		p    Packet
	}{
		{"U2", Packet{Type: "message", ID: "m123", To: a.ID, From: &a, Body: &body}},
		{"W9", Packet{Type: "message-files", ID: "m2", To: a.ID, From: &a, Body: &empty, Files: []string{"F123"}}},
		{"U2", Packet{Type: "ack", ID: "m1", Result: "refused", FileError: "invalid_file_id"}},
		{"U2", roster}, {"U2", emptyRoster}, {"", announcement},
	} {
		wire, err := EncodePacket(tt.user, tt.p)
		if err != nil {
			t.Fatal(err)
		}
		wantPrefix := "cross-ping/discovery/1 "
		if tt.user != "" {
			wantPrefix = "<@" + tt.user + "> cross-ping/1 "
		}
		if !strings.HasPrefix(wire, wantPrefix) {
			t.Fatalf("wrong prefix: %.28s", wire)
		}
		got, err := DecodePacket(tt.user, wire)
		if err != nil || !reflect.DeepEqual(got, tt.p) {
			t.Fatalf("round-trip %s: %#v, %v", tt.p.Type, got, err)
		}
	}
	msg := Packet{Type: "message", ID: "m1", From: &a, To: a.ID, Body: &body}
	if _, err := EncodePacket("", msg); err == nil {
		t.Fatal("accepted discovery message")
	}
	body = strings.Repeat("界", 5461) + "x"
	if _, err := EncodePacket("U1", msg); err != nil {
		t.Fatalf("rejected exact 16 KiB body: %v", err)
	}
	body += "x"
	if _, err := EncodePacket("U1", msg); err == nil {
		t.Fatal("accepted oversized body")
	}
	for i := range 400 {
		b := a
		b.ID = fmt.Sprintf("%040x", i)
		roster.Sessions = append(roster.Sessions, b)
	}
	if _, err := EncodePacket("U1", roster); err == nil {
		t.Fatal("encoded oversized roster")
	}
}

func TestRejectMalformedPackets(t *testing.T) {
	testenv.New(t)
	raw := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, invalid := range []string{
		"cc-bridge/discovery/1 " + raw("{}"),
		"<@U2> cross-ping/1 " + raw("{}"),
		"<@U1> cross-ping/2 " + raw("{}"),
		"<@U1> cross-ping/1 !!!",
		"<@U1> cross-ping/1 " + raw(`{"type":"ack","id":"m1","result":"accepted"}`) + "\n",
		"<@U1> cross-ping/1 " + raw(`{"type":"ack","id":"s1","result":"accepted"}`),
		"<@U1> cross-ping/1 " + raw(`{"type":"ack","id":"m1","result":"read"}`),
		"<@U1> cross-ping/1 " + raw(`{"type":"ack","id":"m1","result":"accepted","body":"private"}`),
		"<@U1> cross-ping/1 " + raw(`{"type":"roster","sessions":null}`),
		"<@U1> cross-ping/1 " + raw(`{"type":"future"}`),
		"<@U1> cross-ping/1 " + raw(`null`),
		"<@U1> cross-ping/1 " + raw(string([]byte{0xff})),
	} {
		if _, err := DecodePacket("U1", invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	// The ASCII wire length includes the mention and the prefix. Pad JSON with legal whitespace.
	prefix := "<@U12> cross-ping/1 "
	jsonText := `{"type":"ack","id":"m1","result":"accepted"}`
	pad := (maxWireText-len(prefix))/4*3 - len(jsonText)
	wire := prefix + raw(jsonText+strings.Repeat(" ", pad))
	if len(wire) != maxWireText {
		t.Fatalf("boundary fixture length %d", len(wire))
	}
	if _, err := DecodePacket("U12", wire); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodePacket("U12", wire+"A"); err == nil {
		t.Fatal("accepted overlong wire")
	}
}

func TestPlainTextBlocks(t *testing.T) {
	testenv.New(t)
	display := strings.Repeat("😀", 2800) + "<@U9>&中文" + strings.Repeat("a", 2800)
	blocks := PlainTextBlocks(display)
	if len(blocks) != 3 || len(PlainTextBlocks("")) != 0 {
		t.Fatalf("unexpected block count %d", len(blocks))
	}
	var rebuilt strings.Builder
	for _, b := range blocks {
		if b.Type != "section" || b.Text.Type != "plain_text" || b.Text.Emoji || !utf8.ValidString(b.Text.Text) || utf8.RuneCountInString(b.Text.Text) > 2800 {
			t.Fatal("invalid display block")
		}
		rebuilt.WriteString(b.Text.Text)
	}
	if rebuilt.String() != display {
		t.Fatal("display changed during splitting")
	}
}

func TestPeerMessageKeys(t *testing.T) {
	testenv.New(t)
	key, err := PeerKey("T1", "B1", "C1", "B2", "U2")
	if err != nil || key != "T1/B1/C1/B2/U2" {
		t.Fatalf("key %q %v", key, err)
	}
	for src, want := range map[string]string{
		"m123": "s4fcb4ce3e7fafdfe857026ceaf50dcfd0df44524",
		"Ev99": "s2e7562cefc1b1d5514ff1abb2dcfa7b96b84e107",
	} {
		got, err := InboundID(key, src)
		if got != want || err != nil {
			t.Fatalf("ID %q %v", got, err)
		}
		second, err := InboundID("T1/B1/C2/B2/U2", src)
		if err != nil || second == got {
			t.Fatal("same source not scoped to peer")
		}
	}
	if _, err := PeerKey("T1", "B1", "C1/B9", "B2", "U2"); err == nil {
		t.Fatal("invalid peer key accepted")
	}
	if _, err := InboundID(key, "Ev!"); err == nil {
		t.Fatal("invalid event ID accepted")
	}
}
