package core

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

var (
	withRef = regexp.MustCompile(`^(.*?)\s*\[([0-9a-f]{6})\]$`)
	// A Slack thread_ts or a Feishu root message ID.
	thread = regexp.MustCompile(`^([^#]+)#([0-9]{1,16}\.[0-9]{6}|om_[A-Za-z0-9_-]{1,64})$`)
)

// LocalParty is the party form of a local session.
func LocalParty(s store.Session) Party {
	return Party{Session: s.Session, Name: s.Name, Ref: s.Ref, Provider: s.Provider, NameSource: s.NameSource, NoticeName: s.NoticeName}
}

// NoticeLabel is how a party is named in user notices and wake lines: "<provider> · <notice name>",
// such as "codex · cyclone", for a local or a remote cross-ping session — the device stays in the
// address, not the label —; the configured name of a remote bot; "cross-ping" for the system. The
// label never routes: replies go to Address.
func NoticeLabel(p Party) string {
	switch {
	case p.System:
		return "cross-ping"
	case p.Remote && p.Host == "" && p.RemoteID == "":
		return p.Name // a configured bot
	case p.Remote:
		name := p.NoticeName
		if name == "" { // an earlier peer: the word of a generated name, or one its identity selects
			name = store.RemoteNoticeFallback(p.PeerKey+"/"+p.RemoteID, p.Name)
		}
		if p.Provider != "" {
			name = p.Provider + " · " + name
		}
		return name
	}
	name, provider := p.NoticeName, p.Provider
	if name == "" {
		// A party written before notice names existed: the session's own notice name while its
		// record exists, otherwise the fallback chosen by its session ID.
		if s, ok := store.Read(p.Session); ok {
			name = s.Notice()
			if provider == "" {
				provider = s.Provider
			}
		} else {
			name = store.NoticeFallback(p.Session, p.Name, p.NameSource, "")
		}
	}
	if provider == "" {
		return name
	}
	return provider + " · " + name
}

// Address is how a party is shown and addressed: "name [ref]" locally; "host/name [ref]" for a
// remote cross-ping session, or "name [ref]" for a configured bot, followed by "#<thread_ts>" when
// the party carries a thread.
func Address(p Party) string {
	switch {
	case p.System:
		return "cross-ping"
	case p.Remote:
		address := addressName(p)
		if p.Ref != "" {
			address += " [" + p.Ref + "]"
		}
		if p.Thread != "" {
			address += "#" + p.Thread
		}
		return address
	}
	return p.Name + " [" + p.Ref + "]"
}

// addressName is the name part of an address: "host/name" for a remote party with a host alias,
// otherwise the name. A name that already holds "/" was stored qualified (session names never
// contain "/") and is used as it is, so the host never appears twice.
func addressName(p Party) string {
	if p.Remote && p.Host != "" && !strings.Contains(p.Name, "/") {
		return p.Host + "/" + p.Name
	}
	return p.Name
}

// ThreadLookup finds the remote party a thread reply goes to: the binding that the local session
// ownerID holds for the thread parent of the remote address base ("host/name [ref]" or a bot's
// "name [ref]"). The Slack adapter provides it; it never guesses by name.
type ThreadLookup func(ownerID, base, parent string) (Party, error)

// ResolveSendTarget resolves the recipient of a send by sender. An address without a thread
// resolves like ResolveTarget. A thread address "<base>#<thread_ts>" needs a complete base address
// with its ref, a local sending session and lookup; it resolves only through lookup, with the
// canonical base and the session's ID, and a failure is returned as it is, never retried as a plain
// address.
func ResolveSendTarget(address string, sender Party, local []store.Session, remote []Party, lookup ThreadLookup) (Party, error) {
	text := strings.TrimSpace(address)
	match := thread.FindStringSubmatch(text)
	if match == nil {
		return ResolveTarget(text, local, remote)
	}
	parts := withRef.FindStringSubmatch(strings.TrimSpace(match[1]))
	if parts == nil || parts[1] == "" {
		return Party{}, fmt.Errorf("A thread address needs the full address with its ref, such as host/name [ref]#<thread_ts>: %s", text)
	}
	if sender.System || sender.Remote || !store.ValidSessionID(sender.Session) {
		return Party{}, errors.New("Replying in a thread needs the identity of the local session that replies.")
	}
	if lookup == nil {
		return Party{}, fmt.Errorf("Thread addresses aren't supported yet: %s", text)
	}
	base, parent := parts[1]+" ["+parts[2]+"]", match[2]
	party, err := lookup(sender.Session, base, parent)
	if err != nil {
		return Party{}, err
	}
	if !party.Remote {
		return Party{}, fmt.Errorf("The thread %s isn't bound to a remote recipient.", text)
	}
	if party.Thread == "" {
		party.Thread = parent
	}
	if party.Thread != parent {
		return Party{}, fmt.Errorf("The thread %s is bound to another thread.", text)
	}
	return party, nil
}

// ResolveTarget resolves address among the online local sessions and, for an address containing
// "/", the remote recipients supplied by the caller.
func ResolveTarget(address string, local []store.Session, remote []Party) (Party, error) {
	text := strings.TrimSpace(address)
	if text == "" {
		return Party{}, errors.New("Missing recipient. Call list_agents first to see available session names.")
	}
	if thread.MatchString(text) {
		base := thread.FindStringSubmatch(text)[1]
		if !strings.Contains(base, "/") {
			return Party{}, errors.New("This thread address requires a remote recipient.")
		}
		// Only ResolveSendTarget resolves threads, through the sending session's binding.
		return Party{}, fmt.Errorf("Thread addresses aren't supported yet: %s", text)
	}
	candidates := make([]Party, 0, len(local))
	if strings.Contains(text, "/") {
		candidates = append(candidates, remote...)
	} else {
		for _, session := range local {
			candidates = append(candidates, LocalParty(session))
		}
	}
	if match := withRef.FindStringSubmatch(text); match != nil {
		name, ref := match[1], match[2]
		for _, candidate := range candidates {
			if candidate.Ref == ref && (name == "" || addressName(candidate) == name) {
				return candidate, nil
			}
		}
		return Party{}, fmt.Errorf("%s wasn't found; it may have exited.", text)
	}
	var byName []Party
	for _, candidate := range candidates {
		if addressName(candidate) == text {
			byName = append(byName, candidate)
		}
	}
	switch {
	case len(byName) == 1:
		return byName[0], nil
	case len(byName) > 1:
		listed := make([]string, len(byName))
		for index, candidate := range byName {
			listed[index] = Address(candidate)
		}
		return Party{}, fmt.Errorf("Several sessions are named %s; include the ref: %s", text, strings.Join(listed, ", "))
	}
	for _, candidate := range candidates {
		if candidate.Ref == text || (!candidate.Remote && candidate.Session == text) {
			return candidate, nil
		}
	}
	return Party{}, fmt.Errorf("No online session named %s. Call list_agents first to see available session names.", text)
}
