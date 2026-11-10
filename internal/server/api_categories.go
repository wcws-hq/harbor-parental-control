package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"harbor/internal/lists"
)

type categoryRow struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Count       int    `json:"count"`
	Source      string `json:"source"` // builtin | imported
	UpdatedAt   int64  `json:"updatedAt"`
	Importing   bool   `json:"importing"` // Harbor is downloading the public lists for it
	LastError   string `json:"lastError"` // why the last automatic download failed, empty if it did not
}

func (s *Server) categoryRow(ctx context.Context, c lists.Category) (categoryRow, error) {
	l, err := s.lists.get(ctx, c.Name)
	if err != nil {
		return categoryRow{}, err
	}
	importedAt, ok, err := s.store.ImportedAt(ctx, c.Name)
	if err != nil {
		return categoryRow{}, err
	}
	st, err := s.store.PresetState(ctx, c.Name)
	if err != nil {
		return categoryRow{}, err
	}
	row := categoryRow{
		Name: c.Name, Label: c.Label, Description: c.Description, Count: l.count, Source: "builtin",
		Importing: s.importing.has(c.Name), LastError: st.LastError,
	}
	if ok {
		row.Source, row.UpdatedAt = "imported", importedAt
	}
	return row, nil
}

func (s *Server) handleCategories(w http.ResponseWriter, r *http.Request, _ User) error {
	out := make([]categoryRow, 0, len(lists.Categories))
	for _, c := range lists.Categories {
		row, err := s.categoryRow(r.Context(), c)
		if err != nil {
			return err
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handlePresets(w http.ResponseWriter, r *http.Request, _ User) error {
	type preset struct {
		Category    string `json:"category"`
		Label       string `json:"label"`
		Description string `json:"description"`
		URL         string `json:"url"`
	}
	out := make([]preset, 0, len(lists.Presets))
	for _, p := range lists.Presets {
		out = append(out, preset{Category: p.Category, Label: p.Label, Description: p.Description, URL: p.URL})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func categoryByName(name string) (lists.Category, bool) {
	for _, c := range lists.Categories {
		if c.Name == name {
			return c, true
		}
	}
	return lists.Category{}, false
}

func (s *Server) handleImportCategory(w http.ResponseWriter, r *http.Request, _ User) error {
	cat, ok := categoryByName(r.PathValue("name"))
	if !ok {
		return errNotFound
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	raw := strings.TrimSpace(in.URL)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || len(raw) > 2048 {
		return errf(http.StatusBadRequest, "Enter a full https address of a domain list.")
	}
	if u.Scheme != "https" {
		return errf(http.StatusBadRequest, "Only https addresses can be imported.")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	domains, err := s.fetch(ctx, raw)
	if err != nil {
		return errf(http.StatusBadRequest, "%s", fetchMessage(err))
	}
	if len(domains) == 0 {
		return errf(http.StatusBadRequest, "That list has no domains in it.")
	}
	if err := s.store.SaveImportedCategory(r.Context(), cat.Name, domains, raw, ms(s.now())); err != nil {
		return err
	}
	if err := s.store.ClearPresetError(r.Context(), cat.Name); err != nil {
		return err
	}
	s.lists.invalidate(cat.Name)
	if err := s.policyChanged(r.Context(), policyScope{All: true}); err != nil {
		return err
	}
	row, err := s.categoryRow(r.Context(), cat)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, row)
	return nil
}

func fetchMessage(err error) string {
	if errors.Is(err, errBlockedAddress) {
		return "That address points to a private or local network. Harbor only downloads lists from the public internet."
	}
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return msg
}

func (s *Server) handleResetCategory(w http.ResponseWriter, r *http.Request, _ User) error {
	cat, ok := categoryByName(r.PathValue("name"))
	if !ok {
		return errNotFound
	}
	if err := s.store.ResetImportedCategory(r.Context(), cat.Name); err != nil {
		return err
	}
	// A reset is deliberate: the automatic import must not bring the list back.
	if err := s.store.OptOutPreset(r.Context(), cat.Name); err != nil {
		return err
	}
	s.lists.invalidate(cat.Name)
	if err := s.policyChanged(r.Context(), policyScope{All: true}); err != nil {
		return err
	}
	row, err := s.categoryRow(r.Context(), cat)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, row)
	return nil
}
