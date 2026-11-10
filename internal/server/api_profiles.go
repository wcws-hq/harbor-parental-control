package server

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"harbor/internal/lists"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

var profileColors = []string{"slate", "teal", "amber", "rose", "indigo", "olive", "clay", "sky"}

const (
	maxProfiles     = 20
	maxHostEntries  = 2000
	maxKeywordCount = 500
	maxKeywordLen   = 80
)

var hostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// cleanHost turns user input ("https://Example.com/path", "example.com:443")
// into a bare lowercase host, or reports false.
func cleanHost(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", false
		}
		s = u.Host
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	h := policy.Normalize(s)
	if h == "" || len(h) > 253 || !hostRE.MatchString(h) {
		return "", false
	}
	return h, true
}

func cleanHostList(in []string, what string) ([]string, error) {
	if len(in) > maxHostEntries {
		return nil, errf(http.StatusBadRequest, "The %s list can hold at most %d sites.", what, maxHostEntries)
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		h, ok := cleanHost(raw)
		if !ok {
			return nil, errf(http.StatusBadRequest, "%q is not a valid site name (%s list).", truncate(raw, 60), what)
		}
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out, nil
}

func cleanKeywords(in []string, what string) ([]string, error) {
	if len(in) > maxKeywordCount {
		return nil, errf(http.StatusBadRequest, "The %s list can hold at most %d words.", what, maxKeywordCount)
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		k, ok := cleanText(strings.ToLower(raw), maxKeywordLen)
		if !ok {
			return nil, errf(http.StatusBadRequest, "A word in the %s list is too long (limit %d characters).", what, maxKeywordLen)
		}
		if k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out, nil
}

func cleanCategories(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, c := range in {
		if !isCategory(c) {
			return nil, errf(http.StatusBadRequest, "%q is not a known category.", truncate(c, 40))
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func isCategory(name string) bool {
	_, ok := categoryByName(name)
	return ok
}

func validTime(s string) bool {
	_, err := time.Parse("15:04", s)
	return err == nil && len(s) == 5
}

func cleanSchedule(in []proto.DayRule) ([]proto.DayRule, error) {
	if len(in) != 0 && len(in) != 7 {
		return nil, errf(http.StatusBadRequest, "The schedule needs seven days, Sunday first.")
	}
	out := normalizeSchedule(in)
	for i, r := range out {
		if r.LimitMin < 0 || r.LimitMin > 1440 {
			return nil, errf(http.StatusBadRequest, "A daily limit must be between 0 and 1440 minutes.")
		}
		if (r.From == "") != (r.To == "") {
			return nil, errf(http.StatusBadRequest, "Set both a start and an end time, or neither.")
		}
		if r.From != "" {
			if !validTime(r.From) || !validTime(r.To) || r.From >= r.To {
				return nil, errf(http.StatusBadRequest, "The allowed time window must be HH:MM and end after it starts.")
			}
		}
		out[i] = r
	}
	return out, nil
}

// cleanProfile validates the editable fields of p and normalizes them in place.
func cleanProfile(p *ProfileView) error {
	name, ok := cleanText(p.Name, 40)
	if !ok || name == "" {
		return errf(http.StatusBadRequest, "Enter a name of up to 40 characters.")
	}
	p.Name = name
	if !slices.Contains(profileColors, p.Color) {
		return errf(http.StatusBadRequest, "Pick one of the available colors.")
	}
	if p.Mode != "open" && p.Mode != "approved" {
		return errf(http.StatusBadRequest, "Mode must be open or approved.")
	}
	var err error
	if p.Categories, err = cleanCategories(p.Categories); err != nil {
		return err
	}
	if p.AskCategories, err = cleanCategories(p.AskCategories); err != nil {
		return err
	}
	if p.Blocked, err = cleanHostList(p.Blocked, "blocked"); err != nil {
		return err
	}
	if p.Allowed, err = cleanHostList(p.Allowed, "allowed"); err != nil {
		return err
	}
	if p.Ask, err = cleanHostList(p.Ask, "ask"); err != nil {
		return err
	}
	if p.BlockKeywords, err = cleanKeywords(p.BlockKeywords, "blocked words"); err != nil {
		return err
	}
	if p.AlertKeywords, err = cleanKeywords(p.AlertKeywords, "alert words"); err != nil {
		return err
	}
	for id, mode := range p.KeywordPacks {
		pk, ok := lists.PackByID(id)
		if !ok {
			return errf(http.StatusBadRequest, "%q is not a known word list.", truncate(id, 40))
		}
		if !lists.ValidMode(mode) {
			return errf(http.StatusBadRequest, "Set the %s word list to off, alert or block.", pk.Label)
		}
		if !pk.Allows(mode) {
			return errf(http.StatusBadRequest, "The %s word list can be off or alert. It never blocks, so a child can still look for help.", pk.Label)
		}
	}
	p.Schedule, err = cleanSchedule(p.Schedule)
	return err
}

func (s *Server) handleProfiles(w http.ResponseWriter, r *http.Request, _ User) error {
	ps, err := s.store.Profiles(r.Context(), s.now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ps)
	return nil
}

func (s *Server) handleProfile(w http.ResponseWriter, r *http.Request, _ User) error {
	p, err := s.store.Profile(r.Context(), r.PathValue("id"), s.now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

func (s *Server) handleCreateProfile(w http.ResponseWriter, r *http.Request, _ User) error {
	var in struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	existing, err := s.store.Profiles(r.Context(), s.now())
	if err != nil {
		return err
	}
	if len(existing) >= maxProfiles {
		return errf(http.StatusConflict, "Harbor supports up to %d children.", maxProfiles)
	}
	p := &ProfileView{
		Profile: proto.Profile{
			ID:           newID(),
			Name:         in.Name,
			Mode:         "open",
			Categories:   []string{"adult", "gambling", "drugs", "malware", "proxy-vpn"},
			KeywordPacks: lists.DefaultModes(),
			SafeSearch:   true,
		},
		Color: in.Color,
	}
	if p.Color == "" {
		p.Color = nextColor(existing)
	}
	if err := cleanProfile(p); err != nil {
		return err
	}
	if err := s.store.InsertProfile(r.Context(), p, ms(s.now())); err != nil {
		return err
	}
	if err := s.reconcileAccounts(r.Context()); err != nil {
		return err
	}
	s.sse.publish("profile", map[string]string{"id": p.ID})
	out, err := s.store.Profile(r.Context(), p.ID, s.now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// nextColor picks the first palette color no child uses yet, then cycles.
func nextColor(existing []*ProfileView) string {
	used := map[string]int{}
	for _, p := range existing {
		used[p.Color]++
	}
	best := profileColors[0]
	for _, c := range profileColors {
		if used[c] < used[best] {
			best = c
		}
	}
	return best
}

func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	var p ProfileView
	if err := decodeJSON(w, r, &p, maxBody); err != nil {
		return err
	}
	p.ID = id
	if err := cleanProfile(&p); err != nil {
		return err
	}
	// Packs the request leaves out keep the choice the child already has.
	cur, err := s.store.Profile(r.Context(), id, s.now())
	if err != nil {
		return err
	}
	packs := maps.Clone(cur.KeywordPacks)
	maps.Copy(packs, p.KeywordPacks)
	p.KeywordPacks = packs
	if err := s.store.UpdateProfile(r.Context(), &p); err != nil {
		return err
	}
	if err := s.policyChanged(r.Context(), policyScope{Profiles: []string{id}}); err != nil {
		return err
	}
	out, err := s.store.Profile(r.Context(), id, s.now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	devs, err := s.store.DevicesForProfiles(r.Context(), []string{id})
	if err != nil {
		return err
	}
	if err := s.store.DeleteProfile(r.Context(), id); err != nil {
		return err
	}
	g, err := s.store.General(r.Context())
	if err != nil {
		return err
	}
	if g.DefaultProfileID != nil && *g.DefaultProfileID == id {
		g.DefaultProfileID = nil
		if err := s.store.SetGeneral(r.Context(), g); err != nil {
			return err
		}
	}
	// Accounts the rule had mapped to this child may now have another default.
	assigned, err := s.store.AssignUnassigned(r.Context())
	if err != nil {
		return err
	}
	devs = append(devs, assigned...)
	if err := s.policyChanged(r.Context(), policyScope{Profiles: []string{id}, Devices: devs}); err != nil {
		return err
	}
	for _, d := range devs {
		s.publishDevice(r.Context(), d)
	}
	writeOK(w)
	return nil
}

func (s *Server) handleLock(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	var in struct {
		Locked bool `json:"locked"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if err := s.store.SetLocked(r.Context(), id, in.Locked); err != nil {
		return err
	}
	if err := s.policyChanged(r.Context(), policyScope{Profiles: []string{id}}); err != nil {
		return err
	}
	return s.respondProfile(w, r, id)
}

func (s *Server) handleBonus(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	var in struct {
		Minutes int `json:"minutes"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if in.Minutes < -1440 || in.Minutes > 1440 {
		return errf(http.StatusBadRequest, "The bonus must be between -1440 and 1440 minutes.")
	}
	loc, _, err := s.location(r.Context())
	if err != nil {
		return err
	}
	today := s.now().In(loc).Format("2006-01-02")
	if err := s.store.AddBonus(r.Context(), id, today, in.Minutes); err != nil {
		return err
	}
	if err := s.policyChanged(r.Context(), policyScope{Profiles: []string{id}}); err != nil {
		return err
	}
	return s.respondProfile(w, r, id)
}

func (s *Server) handleMessage(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	var in struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" || len([]rune(text)) > 280 {
		return errf(http.StatusBadRequest, "The message must be between 1 and 280 characters.")
	}
	if _, err := s.store.Profile(r.Context(), id, s.now()); err != nil {
		return err
	}
	devs, err := s.store.Devices(r.Context())
	if err != nil {
		return err
	}
	var active, mapped []string
	for _, d := range devs {
		if !s.hub.online(d.ID) {
			continue
		}
		for _, a := range d.Accounts {
			if a.ProfileID == nil || *a.ProfileID != id {
				continue
			}
			mapped = append(mapped, d.ID)
			if d.State != nil && d.State.ActiveUser == a.User {
				active = append(active, d.ID)
			}
			break
		}
	}
	targets := active
	if len(targets) == 0 {
		targets = mapped
	}
	delivered := 0
	for _, dev := range targets {
		if s.hub.send(dev, proto.MsgCmd, proto.Cmd{Cmd: proto.CmdMessage, Text: text}) {
			delivered++
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"delivered": delivered})
	return nil
}

func (s *Server) handleAddGrant(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	var in struct {
		Host     string `json:"host"`
		Duration string `json:"duration"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	host, ok := cleanHost(in.Host)
	if !ok {
		return errf(http.StatusBadRequest, "Enter a valid site name.")
	}
	until, err := s.grantUntil(r.Context(), in.Duration)
	if err != nil {
		return err
	}
	if _, err := s.store.Profile(r.Context(), id, s.now()); err != nil {
		return err
	}
	if err := s.store.UpsertGrant(r.Context(), id, host, until, ms(s.now())); err != nil {
		return err
	}
	if err := s.policyChanged(r.Context(), policyScope{Profiles: []string{id}}); err != nil {
		return err
	}
	return s.respondProfile(w, r, id)
}

func (s *Server) handleDeleteGrant(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	host, ok := cleanHost(r.PathValue("host"))
	if !ok {
		return errf(http.StatusBadRequest, "Enter a valid site name.")
	}
	if _, err := s.store.Profile(r.Context(), id, s.now()); err != nil {
		return err
	}
	if err := s.store.DeleteGrant(r.Context(), id, host); err != nil {
		return err
	}
	if err := s.policyChanged(r.Context(), policyScope{Profiles: []string{id}}); err != nil {
		return err
	}
	return s.respondProfile(w, r, id)
}

func (s *Server) respondProfile(w http.ResponseWriter, r *http.Request, id string) error {
	p, err := s.store.Profile(r.Context(), id, s.now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

// location loads the household time zone from the settings.
func (s *Server) location(ctx context.Context) (*time.Location, General, error) {
	g, err := s.store.General(ctx)
	if err != nil {
		return nil, g, err
	}
	loc, err := time.LoadLocation(g.Timezone)
	if err != nil {
		return nil, g, err
	}
	return loc, g, nil
}

// grantUntil converts a duration keyword to a grant expiry in unix ms
// (0 = permanent). "today" ends at local midnight in the settings time zone.
func (s *Server) grantUntil(ctx context.Context, duration string) (int64, error) {
	now := s.now()
	switch duration {
	case "15m":
		return ms(now.Add(15 * time.Minute)), nil
	case "1h":
		return ms(now.Add(time.Hour)), nil
	case "today":
		loc, _, err := s.location(ctx)
		if err != nil {
			return 0, err
		}
		l := now.In(loc)
		return ms(time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc)), nil
	case "always":
		return 0, nil
	}
	return 0, errf(http.StatusBadRequest, "Duration must be 15m, 1h, today or always.")
}
