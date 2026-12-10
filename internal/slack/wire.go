package slack

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
)

const maxWireText = 40000

var (
	userID      = regexp.MustCompile(`^[UW][A-Z0-9]+$`)
	botID       = regexp.MustCompile(`^B[A-Z0-9]+$`)
	teamID      = regexp.MustCompile(`^T[A-Z0-9]+$`)
	channelID   = regexp.MustCompile(`^[CG][A-Z0-9]+$`)
	messageID   = regexp.MustCompile(`^m[a-z0-9]{1,64}$`)
	eventID     = regexp.MustCompile(`^Ev[A-Za-z0-9]+$`)
	routingID   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sessionName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)
	hostName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	instanceID  = regexp.MustCompile(`(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	fileID      = regexp.MustCompile(`^F[A-Z0-9]{1,63}$`)
	errorCode   = regexp.MustCompile(`^[a-z_]{1,64}$`)
)

type Advertisement struct {
	NoticeName  string `json:"noticeName,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	Status      string `json:"status"`
	Attachments bool   `json:"attachments,omitempty"`
}

func (a Advertisement) valid() bool {
	return (a.NoticeName == "" || sessionName.MatchString(a.NoticeName)) && routingID.MatchString(a.ID) && sessionName.MatchString(a.Name) &&
		(a.Provider == "claude" || a.Provider == "codex" || a.Provider == "agy") &&
		(a.Status == "busy" || a.Status == "idle")
}

// Packet contains the wire fields for one message, file reference, acknowledgement or roster.
// A file-only message carries an explicitly empty body; an empty roster carries [].
type Packet struct {
	Summary   string          `json:"summary,omitempty"`
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	To        string          `json:"to,omitempty"`
	From      *Advertisement  `json:"from,omitempty"`
	Body      *string         `json:"body,omitempty"`
	Files     []string        `json:"files,omitzero"`
	Result    string          `json:"result,omitempty"`
	FileError string          `json:"file_error,omitempty"`
	Instance  string          `json:"instance,omitempty"`
	At        *int64          `json:"at,omitempty"`
	Sessions  []Advertisement `json:"sessions,omitzero"`
	Host      string          `json:"host,omitempty"`
}

func (p Packet) valid(discovery bool) bool {
	if discovery && p.Type != "roster" {
		return false
	}
	messageFields := p.Summary != "" || p.To != "" || p.From != nil || p.Body != nil || p.Files != nil
	rosterFields := p.Instance != "" || p.At != nil || p.Sessions != nil || p.Host != ""
	ackFields := p.Result != "" || p.FileError != ""
	switch p.Type {
	case "message", "message-files":
		summary, err := core.NormalizeSummary(p.Summary)
		if err != nil || summary != p.Summary || rosterFields || ackFields {
			return false
		}
		if !messageID.MatchString(p.ID) || !routingID.MatchString(p.To) || p.From == nil || !p.From.valid() ||
			p.Body == nil || len(*p.Body) > 16*1024 || !utf8.ValidString(*p.Body) {
			return false
		}
		if p.Type == "message" {
			return p.Files == nil && strings.TrimSpace(*p.Body) != ""
		}
		if len(p.Files) < 1 || len(p.Files) > 8 {
			return false
		}
		seen := make(map[string]bool)
		for _, id := range p.Files {
			if !fileID.MatchString(id) || seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	case "ack":
		if messageFields || rosterFields || !messageID.MatchString(p.ID) {
			return false
		}
		switch p.Result {
		case "offline", "accepted":
			return p.FileError == ""
		case "refused":
			return p.FileError == "" || errorCode.MatchString(p.FileError)
		}
	case "roster":
		if p.ID != "" || messageFields || ackFields || !instanceID.MatchString(p.Instance) || p.At == nil || *p.At < 0 || p.Sessions == nil ||
			(discovery && !hostName.MatchString(p.Host)) {
			return false
		}
		seen := make(map[string]bool)
		for _, a := range p.Sessions {
			if !a.valid() || seen[a.ID] {
				return false
			}
			seen[a.ID] = true
		}
		return true
	}
	return false
}

// An empty user selects a channel discovery announcement.
func wirePrefix(user string) (string, error) {
	if user == "" {
		return "cross-ping/discovery/1 ", nil
	}
	if !userID.MatchString(user) {
		return "", errors.New("invalid Slack recipient ID")
	}
	return "<@" + user + "> cross-ping/1 ", nil
}

func EncodePacket(user string, p Packet) (string, error) {
	prefix, err := wirePrefix(user)
	if err != nil {
		return "", err
	}
	if !p.valid(user == "") {
		return "", errors.New("invalid cross-ping packet")
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(p); err != nil {
		return "", err
	}
	buf := bytes.TrimSuffix(encoded.Bytes(), []byte{'\n'})
	if len(prefix)+base64.StdEncoding.EncodedLen(len(buf)) > maxWireText {
		return "", errors.New("Message exceeds Slack's wire size limit.")
	}
	return prefix + base64.StdEncoding.EncodeToString(buf), nil
}

func DecodePacket(user, text string) (Packet, error) {
	prefix, err := wirePrefix(user)
	if err != nil {
		return Packet{}, err
	}
	b64, ok := strings.CutPrefix(text, prefix)
	if len(text) > maxWireText || !ok || strings.ContainsAny(b64, "\r\n") {
		return Packet{}, errors.New("invalid cross-ping wire text")
	}
	buf, err := base64.StdEncoding.Strict().DecodeString(b64)
	if err != nil || !utf8.Valid(buf) {
		return Packet{}, errors.New("invalid cross-ping wire encoding")
	}
	var p Packet
	if err := json.Unmarshal(buf, &p); err != nil || !p.valid(user == "") {
		return Packet{}, errors.New("invalid cross-ping packet")
	}
	return p, nil
}

// PeerKey binds routing to the Slack event's authenticated IDs. Its components cannot contain "/".
func PeerKey(team, localBot, channel, remoteBot, remoteUser string) (string, error) {
	if !teamID.MatchString(team) || !botID.MatchString(localBot) || !channelID.MatchString(channel) ||
		!botID.MatchString(remoteBot) || !userID.MatchString(remoteUser) || localBot == remoteBot {
		return "", errors.New("invalid Slack peer identity")
	}
	return strings.Join([]string{team, localBot, channel, remoteBot, remoteUser}, "/"), nil
}

// InboundID uses the wire message ID for bridge peers and the Slack event ID for ordinary bots.
func InboundID(peerKey, sourceID string) (string, error) {
	parts := strings.Split(peerKey, "/")
	if len(parts) != 5 {
		return "", errors.New("invalid Slack peer key")
	}
	if _, err := PeerKey(parts[0], parts[1], parts[2], parts[3], parts[4]); err != nil {
		return "", err
	}
	if !messageID.MatchString(sourceID) && !eventID.MatchString(sourceID) {
		return "", errors.New("invalid inbound message key")
	}
	digest := sha1.Sum([]byte(peerKey + "/" + sourceID))
	return "s" + hex.EncodeToString(digest[:]), nil
}

// Block is a Slack plain-text section; Slack should display mentions and links literally.
type Block struct {
	Type string    `json:"type"`
	Text BlockText `json:"text"`
}

type BlockText struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Emoji bool   `json:"emoji"`
}

func PlainTextBlocks(display string) []Block {
	var blocks []Block
	start, count := 0, 0
	for offset := range display {
		if count == 2800 {
			blocks = append(blocks, Block{"section", BlockText{"plain_text", display[start:offset], false}})
			start, count = offset, 0
		}
		count++
	}
	if start < len(display) {
		blocks = append(blocks, Block{"section", BlockText{"plain_text", display[start:], false}})
	}
	return blocks
}
