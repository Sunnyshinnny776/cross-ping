package feishu

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
)

const (
	wireVersion = "cross-ping/2"
	// Feishu documents 30 KB for rich text and 150 KB for text. Larger content is packed
	// into a text message, with room left for the JSON around it.
	maxReadable = 30_000
	maxPacked   = 140_000
)

var (
	appID       = regexp.MustCompile(`^cli_[A-Za-z0-9]{1,64}$`)
	chatID      = regexp.MustCompile(`^oc_[A-Za-z0-9]{1,64}$`)
	openID      = regexp.MustCompile(`^ou_[A-Za-z0-9]{1,64}$`)
	feishuMsgID = regexp.MustCompile(`^om_[A-Za-z0-9_-]{1,64}$`)
	tenantKey   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	eventID     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	messageID   = regexp.MustCompile(`^m[a-z0-9]{1,64}$`)
	routingID   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sessionName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)
	hostName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	instanceID  = regexp.MustCompile(`(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	placeholder = regexp.MustCompile(`^@_user_[0-9]{1,4}$`)
	fileKey     = regexp.MustCompile(`^file_[A-Za-z0-9_-]{1,200}$`)
	sha256Hex   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errorCode   = regexp.MustCompile(`^[a-z_]{1,64}$`)
	ackText     = regexp.MustCompile(`^cross-ping · (m[a-z0-9]{1,64}) · (accepted|offline|refused)(?: \(([a-z_]{1,64})\))?$`)
)

// MaxFileBytes is Feishu's limit for one uploaded file. A batch also keeps the 8-file,
// 32 MiB limit of attach.
const MaxFileBytes = 30_000_000

// Advertisement is one advertised session, as on Slack but without busy or idle: a Feishu
// roster is posted only when the sessions change, so that state would soon be wrong.
type Advertisement struct {
	NoticeName  string `json:"noticeName,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	Attachments bool   `json:"attachments,omitempty"`
}

// FileRef names one file message of a batch. The authenticated packet vouches for the
// bytes through their size and SHA-256.
type FileRef struct {
	MessageID string `json:"message_id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

func (a Advertisement) valid() bool {
	return (a.NoticeName == "" || sessionName.MatchString(a.NoticeName)) && routingID.MatchString(a.ID) && sessionName.MatchString(a.Name) &&
		(a.Provider == "claude" || a.Provider == "codex" || a.Provider == "agy")
}

// Packet carries one message, file batch, acknowledgement or roster, as on Slack; file
// references name Feishu messages instead of Slack file IDs.
type Packet struct {
	Summary   string          `json:"summary,omitempty"`
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	To        string          `json:"to,omitempty"`
	From      *Advertisement  `json:"from,omitempty"`
	Body      *string         `json:"body,omitempty"`
	Files     []FileRef       `json:"files,omitzero"`
	Result    string          `json:"result,omitempty"`
	FileError string          `json:"file_error,omitempty"`
	Instance  string          `json:"instance,omitempty"`
	At        *int64          `json:"at,omitempty"`
	Sessions  []Advertisement `json:"sessions,omitzero"`
	Host      string          `json:"host,omitempty"`
}

func validFiles(files []FileRef) bool {
	if len(files) < 1 || len(files) > attach.MaxFiles {
		return false
	}
	var total int64
	seen := map[string]bool{}
	for _, f := range files {
		if !feishuMsgID.MatchString(f.MessageID) || seen[f.MessageID] ||
			f.Name == "" || len(f.Name) > 255 || strings.ContainsAny(f.Name, "/\\\x00") ||
			f.Size < 1 || f.Size > MaxFileBytes || !sha256Hex.MatchString(f.SHA256) {
			return false
		}
		seen[f.MessageID] = true
		total += f.Size
	}
	return total <= attach.MaxBytes
}

func (p Packet) valid() bool {
	messageFields := p.Summary != "" || p.To != "" || p.From != nil || p.Body != nil || p.Files != nil
	rosterFields := p.Instance != "" || p.At != nil || p.Sessions != nil || p.Host != ""
	switch p.Type {
	case "message", "message-files":
		summary, err := core.NormalizeSummary(p.Summary)
		if err != nil || summary != p.Summary || rosterFields || p.Result != "" || p.FileError != "" ||
			!messageID.MatchString(p.ID) || !routingID.MatchString(p.To) || p.From == nil || !p.From.valid() ||
			p.Body == nil || len(*p.Body) > 16*1024 || !utf8.ValidString(*p.Body) {
			return false
		}
		if p.Type == "message" {
			return p.Files == nil && strings.TrimSpace(*p.Body) != ""
		}
		return validFiles(p.Files)
	case "ack":
		if messageFields || rosterFields || !messageID.MatchString(p.ID) {
			return false
		}
		switch p.Result {
		case "accepted", "offline":
			return p.FileError == ""
		case "refused":
			return p.FileError == "" || errorCode.MatchString(p.FileError)
		}
		return false
	case "roster":
		if p.ID != "" || messageFields || p.Result != "" || p.FileError != "" || !instanceID.MatchString(p.Instance) || p.At == nil || *p.At < 0 ||
			p.Sessions == nil || !hostName.MatchString(p.Host) {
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

// outgoing is one group message: its Feishu type and content object.
type outgoing struct {
	kind    string // "post" (rich text) or "text"
	content any
}

// element is one piece of a rich text line.
type element map[string]any

// marshal writes JSON without escaping <, > and &, which would double the size of code.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), err
}

// checksum covers every field of a packet. It detects text that Feishu changed on the way;
// the sender's identity comes from the authenticated event.
func checksum(p Packet) string {
	b, _ := marshal(p)
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// textElements splits s so that no element contains "<at": Feishu turns such a tag into a
// real mention, even inside plain text. Readers see the same text.
func textElements(s string) []element {
	var line []element
	start := 0
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '<' && strings.EqualFold(s[i+1:i+3], "at") {
			line = append(line, element{"tag": "text", "text": s[start : i+1]})
			start = i + 1
		}
	}
	return append(line, element{"tag": "text", "text": s[start:]})
}

func richText(title string, to []string, lines []string) (outgoing, error) {
	if len(to) == 0 {
		return outgoing{}, errors.New("invalid Feishu recipient ID")
	}
	var mentions []element
	for _, id := range to {
		if !openID.MatchString(id) {
			return outgoing{}, errors.New("invalid Feishu recipient ID")
		}
		mentions = append(mentions, element{"tag": "at", "user_id": id})
	}
	content := [][]element{mentions}
	for _, line := range lines {
		content = append(content, textElements(line))
	}
	return outgoing{"post", map[string]any{"en_us": map[string]any{"title": title, "content": content}}}, nil
}

// readable reports whether Feishu keeps s unchanged in rich text.
func readable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 && r != '\n' && r != '\t' && r != '\r' || r == 0x7f })
}

func rawID(id string) string {
	b, _ := hex.DecodeString(id)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hexID(raw string) string {
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func dashless(s string) string {
	if s == "-" {
		return ""
	}
	return s
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// EncodeMessage returns a message or file batch that people can read: a title, the summary,
// the body once and unencoded, the file names, and one line of metadata. Text that
// rich text cannot carry exactly is packed instead, under a readable first line.
func EncodeMessage(to, title string, p Packet) (outgoing, error) {
	if !p.valid() || p.Type != "message" && p.Type != "message-files" {
		return outgoing{}, errors.New("invalid cross-ping packet")
	}
	flags := ""
	if p.From.Attachments {
		flags = "a"
	}
	var lines []string
	if p.Summary != "" {
		flags, lines = flags+"s", append(lines, p.Summary)
	}
	if *p.Body != "" {
		flags, lines = flags+"b", append(lines, *p.Body)
	}
	meta := []string{wireVersion, "message", p.ID, rawID(p.To), rawID(p.From.ID), p.From.Provider, p.From.Name, orDash(p.From.NoticeName), "", checksum(p)}
	if len(p.Files) > 0 {
		var names []string
		for _, f := range p.Files {
			names = append(names, f.Name+" ("+humanSize(f.Size)+")")
			meta = append(meta, strings.Join([]string{f.MessageID, strconv.FormatInt(f.Size, 10), rawID(f.SHA256), base64.RawURLEncoding.EncodeToString([]byte(f.Name))}, ":"))
		}
		flags, lines = flags+"f", append(lines, "Files: "+strings.Join(names, ", "))
	}
	meta[8] = flags
	lines = append(lines, strings.Join(meta, " "))
	rich, err := richText(title, []string{to}, lines)
	if err != nil {
		return outgoing{}, err
	}
	content, err := marshal(rich.content)
	if err != nil {
		return outgoing{}, err
	}
	if len(content) <= maxReadable && readable(strings.Join(lines, "\n")) {
		return rich, nil
	}
	buf, err := marshal(p)
	if err != nil {
		return outgoing{}, err
	}
	head := title
	if p.Summary != "" {
		head += ": " + p.Summary
	}
	// The first line is for people only, so characters that could start a mention are swapped for
	// lookalikes. The packed text below keeps the original.
	text := `<at user_id="` + to + `"></at> ` + strings.NewReplacer("<", "‹", "@", "＠").Replace(head) + "\n" + wireVersion + " packed " + base64.StdEncoding.EncodeToString(buf)
	if len(text) > maxPacked {
		return outgoing{}, errors.New("Message exceeds Feishu's wire size limit.")
	}
	return outgoing{"text", map[string]string{"text": text}}, nil
}

// EncodeAck returns a one-line confirmation that people and the peer read alike.
func EncodeAck(to string, p Packet) (outgoing, error) {
	if !openID.MatchString(to) || p.Type != "ack" || !p.valid() {
		return outgoing{}, errors.New("invalid cross-ping packet")
	}
	text := `<at user_id="` + to + `"></at> cross-ping · ` + p.ID + " · " + p.Result
	if p.FileError != "" {
		text += " (" + p.FileError + ")"
	}
	return outgoing{"text", map[string]string{"text": text}}, nil
}

// EncodeRoster returns this device's session list, or its notice that it is going offline,
// which carries no sessions.
func EncodeRoster(to []string, p Packet, offline bool) (outgoing, error) {
	if p.Type != "roster" || !p.valid() || offline && len(p.Sessions) > 0 {
		return outgoing{}, errors.New("invalid cross-ping packet")
	}
	title := fmt.Sprintf("%s · %d sessions", p.Host, len(p.Sessions))
	switch {
	case offline:
		title = p.Host + " · offline"
	case len(p.Sessions) == 1:
		title = p.Host + " · 1 session"
	}
	flags := "-"
	var lines []string
	meta := []string{wireVersion, "roster", p.Instance, strconv.FormatInt(*p.At, 10), p.Host, "", checksum(p)}
	for _, a := range p.Sessions {
		if a.Attachments {
			flags = "a"
		}
		lines = append(lines, a.Name+" · "+a.Provider)
		meta = append(meta, strings.Join([]string{rawID(a.ID), a.Provider, a.Name, orDash(a.NoticeName)}, ":"))
	}
	meta[5] = flags
	return richText(title, to, append(lines, strings.Join(meta, " ")))
}

// errAltered reports a message whose text no longer matches its checksum. It must be
// refused, never delivered.
var errAltered = errors.New("Feishu changed the message text")

// errOldWire reports a peer that still uses the previous message format.
var errOldWire = errors.New("The peer uses an older cross-ping. Update both machines.")

// Decode reads received content. With errAltered the packet holds only the message ID.
func Decode(kind, content string) (Packet, error) {
	switch kind {
	case "post":
		return decodeRichText(content)
	case "text":
		return decodeText(content)
	}
	return Packet{}, errors.New("invalid cross-ping message type")
}

func decodeRichText(content string) (Packet, error) {
	invalid := errors.New("invalid cross-ping rich text")
	var post struct {
		Content [][]struct {
			Tag  string `json:"tag"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal([]byte(content), &post) != nil || len(post.Content) < 2 {
		return Packet{}, invalid
	}
	// Feishu splits out links as "a" elements; their text is what was sent.
	lines := make([]string, len(post.Content)-1)
	for i, line := range post.Content[1:] {
		for _, e := range line {
			if e.Tag == "text" || e.Tag == "a" {
				lines[i] += e.Text
			}
		}
	}
	meta := strings.Split(lines[len(lines)-1], " ")
	lines = lines[:len(lines)-1]
	if len(meta) < 2 || meta[0] != wireVersion {
		return Packet{}, invalid
	}
	switch {
	case meta[1] == "message" && len(meta) >= 10 && messageID.MatchString(meta[2]):
		return decodeMessage(meta, lines)
	case meta[1] == "roster" && len(meta) >= 7:
		return decodeRoster(meta)
	}
	return Packet{}, invalid
}

func decodeMessage(meta, lines []string) (Packet, error) {
	altered := Packet{Type: "altered", ID: meta[2]}
	flags := meta[8]
	body := ""
	p := Packet{Type: "message", ID: meta[2], To: hexID(meta[3]), Body: &body,
		From: &Advertisement{ID: hexID(meta[4]), Provider: meta[5], Name: meta[6], NoticeName: dashless(meta[7]), Attachments: strings.Contains(flags, "a")}}
	flags = strings.TrimPrefix(flags, "a")
	if len(lines) != len(flags) {
		return altered, errAltered
	}
	for i, flag := range flags {
		switch flag {
		case 's':
			p.Summary = lines[i]
		case 'b':
			body = lines[i]
		}
	}
	for _, field := range meta[10:] {
		part := strings.Split(field, ":")
		if len(part) != 4 {
			return altered, errAltered
		}
		size, err := strconv.ParseInt(part[1], 10, 64)
		name, nameErr := base64.RawURLEncoding.Strict().DecodeString(part[3])
		if err != nil || nameErr != nil {
			return altered, errAltered
		}
		p.Type = "message-files"
		p.Files = append(p.Files, FileRef{MessageID: part[0], Size: size, SHA256: hexID(part[2]), Name: string(name)})
	}
	if checksum(p) != meta[9] || !p.valid() {
		return altered, errAltered
	}
	return p, nil
}

func decodeRoster(meta []string) (Packet, error) {
	at, err := strconv.ParseInt(meta[3], 10, 64)
	p := Packet{Type: "roster", Instance: meta[2], At: &at, Host: meta[4], Sessions: []Advertisement{}}
	for _, field := range meta[7:] {
		part := strings.Split(field, ":")
		if len(part) != 4 {
			return Packet{}, errAltered
		}
		p.Sessions = append(p.Sessions, Advertisement{ID: hexID(part[0]), Provider: part[1], Name: part[2], NoticeName: dashless(part[3]), Attachments: meta[5] == "a"})
	}
	if err != nil || checksum(p) != meta[6] || !p.valid() {
		return Packet{}, errAltered
	}
	return p, nil
}

func decodeText(content string) (Packet, error) {
	invalid := errors.New("invalid cross-ping text")
	var message struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(content), &message) != nil {
		return Packet{}, invalid
	}
	rest := message.Text
	for {
		word, after, ok := strings.Cut(rest, " ")
		if !ok || !placeholder.MatchString(word) {
			break
		}
		rest = after
	}
	if rest == message.Text {
		return Packet{}, invalid // no leading mention
	}
	if strings.HasPrefix(rest, "cross-ping/1 ") || strings.HasPrefix(rest, "cross-ping/discovery/1 ") {
		return Packet{}, errOldWire
	}
	if m := ackText.FindStringSubmatch(rest); m != nil {
		p := Packet{Type: "ack", ID: m[1], Result: m[2], FileError: m[3]}
		if !p.valid() {
			return Packet{}, invalid
		}
		return p, nil
	}
	i := strings.LastIndex(rest, wireVersion+" packed ")
	if i < 0 {
		return Packet{}, invalid
	}
	buf, err := base64.StdEncoding.Strict().DecodeString(rest[i+len(wireVersion+" packed "):])
	var p Packet
	if err != nil || !utf8.Valid(buf) || json.Unmarshal(buf, &p) != nil || !p.valid() || p.Type != "message" && p.Type != "message-files" {
		return Packet{}, invalid
	}
	return p, nil
}

// PeerKey binds routing to the authenticated event fields. Its components cannot contain "/".
func PeerKey(tenant, localApp, chat, remote string) (string, error) {
	if !tenantKey.MatchString(tenant) || !appID.MatchString(localApp) || !chatID.MatchString(chat) || !openID.MatchString(remote) {
		return "", errors.New("invalid Feishu peer identity")
	}
	return strings.Join([]string{"feishu", tenant, localApp, chat, remote}, "/"), nil
}

func validPeerKey(key string) bool {
	parts := strings.Split(key, "/")
	if len(parts) != 5 || parts[0] != "feishu" {
		return false
	}
	_, err := PeerKey(parts[1], parts[2], parts[3], parts[4])
	return err == nil
}

func digest(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// InboundID is the local s-form ID of a wire message from a peer.
func InboundID(peerKey, wireID string) (string, error) {
	if !validPeerKey(peerKey) || !messageID.MatchString(wireID) {
		return "", errors.New("invalid inbound message key")
	}
	return "s" + digest(peerKey+"/"+wireID), nil
}

// stagedID names the staging record of one Feishu event, apart from message IDs.
func stagedID(peerKey, event string) (string, error) {
	if !validPeerKey(peerKey) || !eventID.MatchString(event) {
		return "", errors.New("invalid Feishu event key")
	}
	return "s" + digest(peerKey+"/event/"+event), nil
}
