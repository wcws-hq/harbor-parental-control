// Package proto is the wire contract shared by the Harbor server and the
// Harbor agent. Both sides import it; the web app mirrors the JSON shapes
// that are marked "REST" in docs/api-reference.txt.
package proto

import (
	"encoding/json"
	"time"
)

// Fixed loopback ports used on the monitored computer.
const (
	ProxyPort = 47830 // filtering proxy, 127.0.0.1 only
	IPCPort   = 47831 // service <-> per-user helper, 127.0.0.1 only
)

// BlockPathPrefix is reserved on every host by the proxy. Requests to
// http(s)://<any blocked host>/__harbor/... are answered by the agent itself.
const BlockPathPrefix = "/__harbor/"

// ---------------------------------------------------------------- Policy

// Policy is what an agent enforces. Served by GET /api/agent/policy. It is
// small; category domain lists are fetched separately by hash.
type Policy struct {
	Rev      int64               `json:"rev"`
	TZ       string              `json:"tz"`       // IANA zone for schedules, e.g. "America/Toronto"
	Accounts map[string]string   `json:"accounts"` // lowercase OS username -> profile id. Absent or "" = not monitored.
	Profiles map[string]*Profile `json:"profiles"`
	Lists    map[string]ListInfo `json:"lists"` // category -> list info (only categories used by some profile)
	Settings DeviceSettings      `json:"settings"`
}

type ListInfo struct {
	Hash  string `json:"hash"`  // content hash; fetch GET /api/agent/lists/{category}
	Count int    `json:"count"` // number of domains
}

type DeviceSettings struct {
	// InspectAllHTTPS: decrypt every HTTPS request so full URLs, page titles
	// and search terms are logged. When false only blocked hosts, search
	// engines and approval-mode navigations are decrypted.
	InspectAllHTTPS bool `json:"inspectAllHttps"`
}

type Profile struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	// Mode "open": anything not blocked is allowed.
	// Mode "approved": top-level page navigations to hosts that are not
	// allowed/granted are blocked with an "ask permission" button.
	Mode string `json:"mode"`

	Categories    []string `json:"categories"`    // categories that are blocked outright (never ask)
	AskCategories []string `json:"askCategories"` // categories that are blocked but may be requested
	Blocked       []string `json:"blocked"`       // blacklist: blocked outright (never ask)
	Allowed       []string `json:"allowed"`       // always allowed
	Ask           []string `json:"ask"`           // blocked but may be requested
	BlockKeywords []string `json:"blockKeywords"` // search terms that are blocked outright
	AlertKeywords []string `json:"alertKeywords"` // search/typed terms that raise an alert

	// KeywordPacks maps a word pack id to "off", "alert" or "block". Only the
	// REST profile carries it. The policy an agent receives has the packs
	// already merged into BlockKeywords and AlertKeywords and leaves this out.
	KeywordPacks map[string]string `json:"keywordPacks,omitempty"`

	SafeSearch bool `json:"safeSearch"`

	Schedule []DayRule `json:"schedule"` // exactly 7 entries, index 0 = Sunday. Empty = no restrictions.

	Locked       bool   `json:"locked"`       // parent pressed Lock
	BonusDate    string `json:"bonusDate"`    // "2026-11-09" in policy TZ; bonus is valid only that day
	BonusMinutes int    `json:"bonusMinutes"` // extra minutes added to today's limit

	Grants []Grant `json:"grants"` // approved sites
}

// Grant is an approved site. Until is unix milliseconds; 0 means permanent.
type Grant struct {
	Host  string `json:"host"`
	Until int64  `json:"until"`
}

// DayRule restricts one weekday. Empty From/To = no time window. LimitMin 0 =
// no daily limit. Off = no computer use at all that day.
type DayRule struct {
	From     string `json:"from"` // "15:00"
	To       string `json:"to"`   // "20:30"; windows never cross midnight, use "23:59" for end of day
	LimitMin int    `json:"limitMin"`
	Off      bool   `json:"off"`
}

// ---------------------------------------------------------------- Device state

// Session is one account on the computer. A signed-in account has state
// "active" or "locked" (or "disconnected" while switched away). An account that
// exists but has never signed in is reported as "disconnected" with Since 0.
type Session struct {
	User      string `json:"user"`
	State     string `json:"state"`               // "active" | "locked" | "disconnected"
	Since     int64  `json:"since"`               // unix ms, 0 if unknown
	Admin     bool   `json:"admin"`               // administrator account; false when the agent cannot tell
	ProfileID string `json:"profileId,omitempty"` // filled by the server
}

type Foreground struct {
	App   string `json:"app"`   // process / application name, e.g. "chrome.exe", "Minecraft"
	Title string `json:"title"` // window title
}

type SiteInfo struct {
	Host  string `json:"host"`
	URL   string `json:"url"`
	Title string `json:"title"`
	TS    int64  `json:"ts"`
}

type Health struct {
	ProxyOK     bool     `json:"proxyOk"`     // system proxy points at us
	CAOK        bool     `json:"caOk"`        // local CA trusted by the OS
	QUICBlocked bool     `json:"quicBlocked"` // UDP/443 blocked so browsers fall back to TCP
	DNSOK       bool     `json:"dnsOk"`       // the OS sends name lookups to Harbor's DNS filter
	HelperOK    bool     `json:"helperOk"`    // per-user helper is running for the active user
	ScreenOK    bool     `json:"screenOk"`    // screenshots permitted
	Issues      []string `json:"issues"`      // human-readable problems
}

// DeviceState is the live picture of one computer. Sent on change and at
// least every 10 seconds.
type DeviceState struct {
	TS           int64          `json:"ts"`
	Sessions     []Session      `json:"sessions"`
	ActiveUser   string         `json:"activeUser"` // user at the console, "" if nobody
	Locked       bool           `json:"locked"`
	LockReason   string         `json:"lockReason"` // "", "parent", "schedule", "limit"
	IdleSec      int            `json:"idleSec"`
	Foreground   *Foreground    `json:"foreground,omitempty"`
	Site         *SiteInfo      `json:"site,omitempty"` // most recent page navigation
	UsedTodaySec map[string]int `json:"usedTodaySec"`   // lowercase OS user -> active seconds today
	ScreenOn     bool           `json:"screenOn"`       // live view currently streaming
	Health       Health         `json:"health"`
}

// ---------------------------------------------------------------- Events

// Event kinds.
const (
	KindSession = "session" // SessionData
	KindWeb     = "web"     // WebData
	KindSearch  = "search"  // SearchData
	KindBlock   = "block"   // BlockData
	KindApp     = "app"     // AppData
	KindUsage   = "usage"   // UsageData
	KindAlert   = "alert"   // AlertData
	KindTamper  = "tamper"  // TamperData
	KindRequest = "request" // RequestData (written by the server)
)

// Event is one thing that happened on a computer. ID is a client-generated
// unique id (uuid) so that retries are idempotent.
type Event struct {
	ID   string          `json:"id"`
	TS   int64           `json:"ts"` // unix ms
	Kind string          `json:"kind"`
	User string          `json:"user"` // lowercase OS user, "" if none
	Data json.RawMessage `json:"data"`
}

// StoredEvent is an Event after the server stored it. This is also the REST
// shape returned by GET /api/events.
type StoredEvent struct {
	Seq        int64           `json:"seq"` // server row id, increasing
	DeviceID   string          `json:"deviceId"`
	DeviceName string          `json:"deviceName"`
	ProfileID  string          `json:"profileId"` // "" when the user is not monitored
	User       string          `json:"user"`
	TS         int64           `json:"ts"`
	Kind       string          `json:"kind"`
	Data       json.RawMessage `json:"data"`
}

type SessionData struct {
	State string `json:"state"`         // "login" | "logout" | "lock" | "unlock" | "forced-lock"
	Why   string `json:"why,omitempty"` // for forced-lock: "parent" | "schedule" | "limit"
}

type WebData struct {
	Host      string `json:"host"`
	URL       string `json:"url"`   // full URL when decrypted, otherwise "https://host/"
	Title     string `json:"title"` // page title when known
	Decrypted bool   `json:"decrypted"`
	Browser   string `json:"browser,omitempty"`
}

type SearchData struct {
	Engine string `json:"engine"` // "Google", "Bing", "YouTube", ...
	Query  string `json:"query"`
	URL    string `json:"url"`
}

type BlockData struct {
	Host    string `json:"host"`
	URL     string `json:"url"`
	Reason  string `json:"reason"`           // "blacklist" | "category" | "ip-address" (public IP literal, never askable) | "ask-list" | "not-approved" | "keyword"
	Detail  string `json:"detail"`           // category name; for "keyword" the agent sends the matched word and the server stores the word pack label instead (the parent's own words stay as written)
	Askable bool   `json:"askable"`          // block page offered "Ask permission"
	Source  string `json:"source,omitempty"` // "dns" when blocked at name lookup, empty for the web proxy
}

type AppData struct {
	App     string `json:"app"`
	Title   string `json:"title"` // most common window title in the interval
	Seconds int    `json:"seconds"`
}

type UsageData struct {
	Seconds int `json:"seconds"` // active (non-idle, unlocked) seconds in this interval
}

type AlertData struct {
	Reason string `json:"reason"` // "keyword"
	Term   string `json:"term"`
	Source string `json:"source"`         // "search"
	Detail string `json:"detail"`         // the query or text around the term
	Pack   string `json:"pack,omitempty"` // label of the word pack the term belongs to; set by the server, empty for the parent's own words
}

type TamperData struct {
	Detail string `json:"detail"` // e.g. "System proxy was changed and restored"
}

type RequestData struct {
	RequestID string `json:"requestId"`
	Host      string `json:"host"`
	Status    string `json:"status"`   // "pending" | "allowed" | "denied"
	Duration  string `json:"duration"` // "15m" | "1h" | "today" | "always" | "" (site requests)
	Kind      string `json:"kind"`     // "site" | "time"
	Minutes   int    `json:"minutes"`  // time requests: minutes asked (pending) or granted (allowed)
	DecidedBy string `json:"decidedBy"`
}

// ---------------------------------------------------------------- WebSocket

// WebSocket endpoint: GET /api/agent/ws with "Authorization: Bearer <token>".
// Every frame is a JSON-encoded Envelope.
type Envelope struct {
	T    string          `json:"t"`
	Data json.RawMessage `json:"d,omitempty"`
}

// Agent -> server message types.
const (
	MsgHello  = "hello"  // Hello
	MsgState  = "state"  // DeviceState
	MsgEvents = "events" // EventsBatch; server replies MsgAck
	MsgAsk    = "ask"    // Ask
	MsgScreen = "screen" // Screen
	MsgPong   = "pong"   // nil
)

// Server -> agent message types.
const (
	MsgWelcome  = "welcome"  // Welcome
	MsgPolicy   = "policy"   // PolicyNotice: refetch GET /api/agent/policy
	MsgAck      = "ack"      // Ack
	MsgCmd      = "cmd"      // Cmd
	MsgDecision = "decision" // Decision
	MsgPing     = "ping"     // nil
)

type Hello struct {
	Version   string `json:"version"`
	OS        string `json:"os"` // "windows" | "darwin"
	Arch      string `json:"arch"`
	Hostname  string `json:"hostname"`
	PolicyRev int64  `json:"policyRev"`
}

type Welcome struct {
	ServerTime int64 `json:"serverTime"`
	PolicyRev  int64 `json:"policyRev"`
}

type PolicyNotice struct {
	Rev int64 `json:"rev"`
}

type EventsBatch struct {
	Seq    int64   `json:"seq"` // monotonic per agent; server acks the highest durably stored
	Events []Event `json:"events"`
}

type Ack struct {
	Seq int64 `json:"seq"`
}

// Ask: the child pressed "Ask permission" on a block page.
type Ask struct {
	ID      string `json:"id"` // client uuid; also used by the block page to poll
	User    string `json:"user"`
	Host    string `json:"host"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Note    string `json:"note"`    // optional free text typed by the child
	Kind    string `json:"kind"`    // "site" (default when empty) | "time"
	Minutes int    `json:"minutes"` // for kind "time": minutes the child asks for (5..180)
}

type Screen struct {
	TS   int64  `json:"ts"`
	W    int    `json:"w"`
	H    int    `json:"h"`
	JPEG []byte `json:"jpeg"` // base64 in JSON
}

// Command names.
const (
	CmdMessage   = "message"   // show Text to the active user
	CmdScreenOn  = "screen_on" // stream screenshots for TTLSec seconds (renewed by repeating)
	CmdScreenOff = "screen_off"
)

type Cmd struct {
	Cmd    string `json:"cmd"`
	Text   string `json:"text,omitempty"`
	TTLSec int    `json:"ttlSec,omitempty"`
}

// Decision answers an Ask.
type Decision struct {
	ID       string `json:"id"`
	Decision string `json:"decision"` // "allow" | "deny"
	Host     string `json:"host"`
	Until    int64  `json:"until"`   // unix ms, 0 = permanent (only meaningful for allow)
	Kind     string `json:"kind"`    // "site" (default when empty) | "time"
	Minutes  int    `json:"minutes"` // for kind "time": minutes granted
}

// ---------------------------------------------------------------- REST (agent)

// POST /api/agent/pair (no auth)
type PairRequest struct {
	Code     string `json:"code"`
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
}

type PairResponse struct {
	DeviceID string `json:"deviceId"`
	Token    string `json:"token"`
}

// ---------------------------------------------------------------- helpers

func Pack(t string, v any) ([]byte, error) {
	var raw json.RawMessage
	if v != nil {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return json.Marshal(Envelope{T: t, Data: raw})
}

func Unpack(b []byte, v any) error { return json.Unmarshal(b, v) }

func Now() int64 { return time.Now().UnixMilli() }
