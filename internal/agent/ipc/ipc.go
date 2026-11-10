// Package ipc is the loopback channel between the agent service and the
// per-user helper processes.
//
// The helper is the client: it posts a status report every two seconds,
// long-polls for commands (lock, notify, screenshot) and posts back their
// results. The service is the server and never dials out to a helper, so it
// works the same whichever side restarts.
//
// The helper runs as the person being supervised, so nothing it says is
// trusted for enforcement. The service never takes lock state, idle time or
// identity from a report: those come from the operating system. A report only
// supplies what the service cannot see from outside the session (the
// foreground window and the screenshots), and every field of it is checked and
// size-capped. Access to the port is guarded in layers:
//
//   - requests a web page cannot forge (JSON content type, no Origin header,
//     loopback Host);
//   - the operating system names the process that owns each connection and the
//     service accepts only the installed Harbor binary running in the console
//     user's own session (Options.Peer);
//   - where the operating system cannot name the process, the helper must
//     present the nonce the service gave the helpers it started itself;
//   - a connection cap, read and write timeouts, and a 1 MiB body limit.
//
// A child can still run the installed helper as themselves and feed it a fake
// screen through the debugger; that costs them the foreground-app log and the
// live view, which they control anyway, and nothing else: locking and time
// accounting never depend on it.
package ipc

import "harbor/internal/proto"

// Endpoints served by the service.
const (
	PathReport = "/v1/report"
	PathPoll   = "/v1/poll"
	PathResult = "/v1/result"
)

// Command names.
const (
	CmdLock       = "lock"
	CmdNotify     = "notify"
	CmdScreenshot = "screenshot"
)

// Report is the helper's periodic status.
type Report struct {
	Instance    string           `json:"instance"` // random per helper process
	User        string           `json:"user"`
	Nonce       string           `json:"nonce,omitempty"` // the service's launch nonce, when the helper has one
	Foreground  proto.Foreground `json:"foreground"`
	ScreenIssue string           `json:"screenIssue"` // why screenshots are not working, "" when fine
	Issues      []string         `json:"issues,omitempty"`
}

// ReportReply tells the helper what the service wants.
type ReportReply struct {
	// Standby is true when another helper process owns this user, or the
	// reported user is not the console user. A standby helper keeps reporting
	// but polls for nothing.
	Standby bool `json:"standby"`
}

// Command is one action for the helper to run.
type Command struct {
	ID       string `json:"id"`
	Cmd      string `json:"cmd"`
	Title    string `json:"title,omitempty"`
	Text     string `json:"text,omitempty"`
	MaxWidth int    `json:"maxWidth,omitempty"`
	Quality  int    `json:"quality,omitempty"`
}

// Result answers a Command.
type Result struct {
	ID         string `json:"id"`
	Error      string `json:"error,omitempty"`
	Permission bool   `json:"permission,omitempty"` // Error is a missing OS permission
	JPEG       []byte `json:"jpeg,omitempty"`
	W          int    `json:"w,omitempty"`
	H          int    `json:"h,omitempty"`
}
