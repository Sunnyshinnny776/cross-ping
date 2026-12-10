// Package store persists cross-ping's state: the session registry, inboxes and the outbox,
// receipts, idle subscriptions, watcher ownership, locks and the enable switch.
package store

// Session is a session record, sessions/<id>.json.
type Session struct {
	Session       string `json:"session"`
	Ref           string `json:"ref"`
	Provider      string `json:"provider"`
	HostPID       int    `json:"hostPid,omitempty"`
	HostStartedAt int64  `json:"hostStartedAt,omitempty"`
	HostName      string `json:"hostName,omitempty"` // verified host executable name
	Cwd           string `json:"cwd,omitempty"`
	Tty           string `json:"tty,omitempty"`
	Home          string `json:"home,omitempty"`
	Name          string `json:"name"`
	NameSource    string `json:"nameSource"`
	NoticeName    string `json:"noticeName,omitempty"` // short name shown in notices
	Status        string `json:"status"`
	StartedAt     int64  `json:"startedAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// Values of Session.NameSource and Session.Status.
const (
	NameGenerated = "generated"
	NameCustom    = "custom"

	StatusIdle = "idle"
	StatusBusy = "busy"
)

// Registration carries what an integration reports when it registers a session.
type Registration struct {
	ID            string
	Provider      string
	HostPID       int // 0 when the host was not detected
	Cwd           string
	Tty           string
	Home          string
	Status        string
	PreferredName string // CROSS_PING_NAME
	Account       string // account label of the agent home
}

// Party is the sender or recipient of a message. Exactly one of the three shapes is used: a local
// session, the system sender, or a remote party.
type Party struct {
	System bool `json:"system,omitempty"`

	Session    string `json:"session,omitempty"`
	Name       string `json:"name,omitempty"`
	Ref        string `json:"ref,omitempty"`
	Provider   string `json:"provider,omitempty"`
	NameSource string `json:"nameSource,omitempty"`
	NoticeName string `json:"noticeName,omitempty"` // short name shown in notices; absent in earlier records

	Remote             bool   `json:"remote,omitempty"`
	Channel            string `json:"channel,omitempty"` // remote channel; empty is Slack
	PeerKey            string `json:"peerKey,omitempty"`
	Host               string `json:"host,omitempty"`
	RemoteID           string `json:"remoteId,omitempty"`
	Thread             string `json:"thread,omitempty"`
	AcceptsAttachments bool   `json:"acceptsAttachments,omitempty"`
}

// StorageNotice is the local system's measurement of private attachment usage.
type StorageNotice struct {
	UsedBytes int64 `json:"usedBytes"`
	FileCount int   `json:"fileCount"`
}

// Message is a queued message file.
type Message struct {
	ID            string         `json:"id"`
	From          Party          `json:"from"`
	To            Party          `json:"to"`
	Body          string         `json:"body"`
	Summary       string         `json:"summary,omitempty"` // one line written by the sender
	StorageNotice *StorageNotice `json:"storageNotice,omitempty"`
	CreatedAt     int64          `json:"createdAt"`
	Status        string         `json:"status"`
	Attachments   []string       `json:"attachments,omitempty"`
	Seq           int64          `json:"seq,omitempty"` // position in its local inbox; 0 in earlier files
}

// Receipt is the metadata of one message, sent/<id>.json; it never holds the body.
type Receipt struct {
	ID            string         `json:"id"`
	From          Party          `json:"from"`
	To            Party          `json:"to"`
	CreatedAt     int64          `json:"createdAt"`
	Summary       string         `json:"summary,omitempty"` // the message's summary, for the sender's side too
	StorageNotice *StorageNotice `json:"storageNotice,omitempty"`
	Attachments   []string       `json:"attachments,omitempty"` // received messages only

	Status           string     `json:"status"`
	ReasonCode       string     `json:"reasonCode,omitempty"`
	Reason           string     `json:"reason,omitempty"`
	Transport        *Transport `json:"transport,omitempty"`
	Uncertain        bool       `json:"uncertain,omitempty"`
	NoWake           bool       `json:"noWake,omitempty"`
	DispatchingFiles bool       `json:"dispatchingFiles,omitempty"`
	WakeRequested    bool       `json:"wakeRequested,omitempty"` // codex queue accepted the wake
	WakeRef          string     `json:"wakeRef,omitempty"`       // the ref codex printed for it
	WakeShared       bool       `json:"wakeShared,omitempty"`    // a wake of the recipient was already pending
	Posting          bool       `json:"posting,omitempty"`
	// CompletingFilesAt is when the adapter first did something that may have shared the files with
	// the channel. While it is set, the message may be unconfirmed but never undelivered or expired.
	CompletingFilesAt int64 `json:"completingFilesAt,omitempty"`
	PostedAt          int64 `json:"postedAt,omitempty"`
	AckBy             int64 `json:"ackBy,omitempty"`
	RetryAt           int64 `json:"retryAt,omitempty"`
	UpdatedAt         int64 `json:"updatedAt"`
}

// Transport describes how a message left or was emitted.
type Transport struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref,omitempty"`
	Thread string `json:"thread,omitempty"`
}

// ReceiptPatch changes a fresh copy of a receipt under the receipts lock.
type ReceiptPatch func(r *Receipt)

// Receipt states.
const (
	Queued        = "queued"
	Pending       = "pending"
	Delivered     = "delivered"
	Posted        = "posted"
	Accepted      = "accepted"
	Unconfirmed   = "unconfirmed"
	Undeliverable = "undeliverable"
	Expired       = "expired"
)

// Reason codes.
const (
	ReasonDisabled              = "disabled"
	ReasonTargetOffline         = "target_offline"
	ReasonTargetEnded           = "target_ended"
	ReasonAttachmentRejected    = "attachment_rejected"
	ReasonAttachmentInterrupted = "attachment_interrupted"
	ReasonRemoteOffline         = "remote_offline"
	ReasonRemoteRefused         = "remote_refused"
	ReasonThreadNotOwned        = "thread_not_owned"
	ReasonTooLarge              = "too_large"
	ReasonSlackError            = "slack_error"
	ReasonFeishuError           = "feishu_error"
	ReasonPostInterrupted       = "post_interrupted"
	ReasonNoAck                 = "no_ack"
	ReasonCodexMissing          = "codex_missing"
	ReasonCodexHomeUnknown      = "codex_home_unknown"
	ReasonCodexQueueFailed      = "codex_queue_failed"
	ReasonCodexQueueTimeout     = "codex_queue_timeout"
	ReasonQueueFailed           = "queue_failed" // a queue write failed
)

// Transport kinds.
const (
	TransportCodexQueue   = "codex-queue"
	TransportInbox        = "inbox"
	TransportClaudeRewake = "claude-rewake"
	TransportPromptInject = "prompt-inject"
	TransportAgyHook      = "agy-hook"
	TransportCheckInbox   = "check-inbox"
	TransportSlack        = "slack"
	TransportSlackBridge  = "slack-bridge"
	TransportFeishuBridge = "feishu-bridge"
)

// Remote channels: a remote party without a channel is Slack's.
const (
	ChannelSlack  = "slack"
	ChannelFeishu = "feishu"
)

// Options is the content of the enable switch, <home>/enabled.json.
type Options struct {
	CodexApprove []string `json:"codexApprove"`
	ClaudeAllow  []string `json:"claudeAllow"`
	AgyAllow     []string `json:"agyAllow"`
	Wake         bool     `json:"wake"`
	EditGuard    bool     `json:"editGuard"`
}

// Tool groups in their fixed order.
var ToolGroups = []struct {
	Name  string
	Tools []string
}{
	{"view", []string{"list_agents", "list_reservations", "check_inbox"}},
	{"send", []string{"send_message"}},
	{"reserve", []string{"reserve_files", "release_files"}},
	{"name", []string{"set_name"}},
}
