package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
)

const (
	settingsPath       = "/settings"
	boardSettingsPath  = "/boards/{key}/settings"
	settingsDialogHost = "#settings-dialog"

	fieldValue         = "value"
	fieldUnit          = "unit"
	fieldBoardKey      = "key"
	fieldBoardName     = "name"
	fieldDefaultBranch = "default_branch"

	wholeNumber = "must be a whole number"
)

var errSettingsNotConfigured = errors.New("web: the settings are not configured")

type settingsPage struct {
	Areas     []settingRows
	Boards    []board.Board
	Catalogue catalogueView
}

type boardSettingsPage struct {
	Board    boardDetails
	Areas    []settingRows
	ClearOut clearOutView
}

type settingRows struct {
	Title string
	Rows  []settingRow
}

type settingRow struct {
	Key     string
	Name    string
	Hint    string
	Path    string
	Value   string
	Unit    string
	Units   []settings.DurationUnit
	Options []settingOption
	Origin  string
	Own     bool
	Problem string
	Saved   string
	Swapped bool
}

type settingOption struct {
	Value string
	Name  string
}

type savedSetting struct {
	Row      settingRow
	Followed []settingRow
}

type boardDetails struct {
	board.Board
	Path     string
	Problems map[string]string
	Saved    string
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, settingsPath, s.withSettings(s.instanceSettings))
		s.handle(r, http.MethodGet, boardSettingsPath, s.withSettings(s.boardSettings))
		for _, aw := range slices.Concat(settingWrites, catalogueWrites, clearOutWrites) {
			s.handleWithin(r, http.MethodPost, aw.path, aw.timeout, s.withSettings(s.administer("settings", settingsDialogHost, aw)))
		}
	})
}

var settingWrites = []adminWrite{
	{path: settingsPath + "/values/{setting}", do: (*Site).saveSetting, refused: (*Site).refusedSetting},
	{path: boardSettingsPath + "/values/{setting}", do: (*Site).saveSetting, refused: (*Site).refusedSetting},
	{path: boardSettingsPath + "/values/{setting}/reset", do: (*Site).resetSetting},
	{path: boardSettingsPath + "/details", do: (*Site).saveBoardDetails, refused: (*Site).refusedBoardDetails},
}

func (s *Site) withSettings(h pageHandler) pageHandler {
	return func(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
		d := s.deps
		if d.Settings == nil || d.Catalogue == nil || d.Clearouts == nil || d.Boards == nil || d.StepUps == nil {
			return errSettingsNotConfigured
		}
		return h(w, r, p)
	}
}

func settingsPathOf(boardKey string) string {
	if boardKey == "" {
		return settingsPath
	}
	return "/boards/" + url.PathEscape(boardKey) + settingsPath
}

func (s *Site) instanceSettings(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	areas, err := s.settingAreas(r, p, "")
	if err != nil {
		return err
	}
	boards, err := s.boards(r, p)
	if err != nil {
		return err
	}
	products, err := s.catalogue(r, "")
	if err != nil {
		return err
	}
	return s.render(w, r, p, "settings", view{Title: "Settings", Data: settingsPage{Areas: areas, Boards: boards, Catalogue: products}})
}

func (s *Site) boardSettings(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	b, err := s.deps.Boards.Get(r.Context(), p.AccountID, strings.ToUpper(r.PathValue("key")))
	if err != nil {
		return err
	}
	areas, err := s.settingAreas(r, p, b.Key)
	if err != nil {
		return err
	}
	clearOut, err := s.clearOut(r, p, b.Key)
	if err != nil {
		return err
	}
	return s.render(w, r, p, "board_settings", view{Title: "Settings of " + b.Key, Data: boardSettingsPage{Board: detailsOf(b), Areas: areas, ClearOut: clearOut}})
}

func (s *Site) settingValues(r *http.Request, p auth.Principal, boardKey string) (map[string]settings.Value, error) {
	var values []settings.Value
	var err error
	if boardKey == "" {
		values, err = s.deps.Settings.ListInstance(r.Context())
	} else {
		values, err = s.deps.Settings.ListBoard(r.Context(), p.AccountID, boardKey)
	}
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]settings.Value, len(values))
	for _, v := range values {
		byKey[v.Key] = v
	}
	return byKey, nil
}

func (s *Site) settingAreas(r *http.Request, p auth.Principal, boardKey string) ([]settingRows, error) {
	values, err := s.settingValues(r, p, boardKey)
	if err != nil {
		return nil, err
	}
	var out []settingRows
	for _, area := range settingAreas {
		rows := settingRows{Title: area.title}
		for _, text := range area.settings {
			row, ok, err := newSettingRow(text, values, boardKey)
			if err != nil {
				return nil, err
			}
			if ok {
				rows.Rows = append(rows.Rows, row)
			}
		}
		if len(rows.Rows) > 0 {
			out = append(out, rows)
		}
	}
	return out, nil
}

func newSettingRow(text settingText, values map[string]settings.Value, boardKey string) (settingRow, bool, error) {
	def, known := settings.Lookup(text.key)
	value, found := values[text.key]
	if !known || !found || boardKey != "" && def.Levels&settings.LevelBoard == 0 {
		return settingRow{}, false, nil
	}
	row := settingRow{
		Key:    def.Key,
		Name:   def.Name,
		Hint:   text.hint,
		Path:   settingsPathOf(boardKey) + "/values/" + def.Key,
		Origin: originText(def, value.Source, boardKey),
		Own:    value.Source == settings.SourceBoard,
	}
	if limits := rangeText(def); limits != "" {
		row.Hint = strings.TrimSpace(row.Hint + " " + sentence(limits))
	}
	switch def.Kind {
	case settings.KindDuration:
		var ms int64
		if err := json.Unmarshal(value.Value, &ms); err != nil {
			return settingRow{}, false, fmt.Errorf("web: setting %s: %w", def.Key, err)
		}
		unit := settings.DurationUnitOf(ms)
		row.Value, row.Unit, row.Units = strconv.FormatInt(ms/unit.Milliseconds, 10), unit.Key, settings.DurationUnits()
	case settings.KindInt:
		row.Value = string(value.Value)
	case settings.KindBool:
		row.Value, row.Options = string(value.Value), []settingOption{{"true", "On"}, {"false", "Off"}}
	case settings.KindEnum:
		if err := json.Unmarshal(value.Value, &row.Value); err != nil {
			return settingRow{}, false, fmt.Errorf("web: setting %s: %w", def.Key, err)
		}
		for _, choice := range def.Values {
			row.Options = append(row.Options, settingOption{choice, strings.ToUpper(choice[:1]) + choice[1:]})
		}
	}
	return row, true, nil
}

func originText(def settings.Def, source settings.Source, boardKey string) string {
	switch {
	case source == settings.SourceBoard:
		return "Set on this board."
	case source == settings.SourceInstance && boardKey != "":
		return "Inherited from the instance."
	case source == settings.SourceInstance:
		return "Set for the instance."
	case def.DefaultFrom != "":
		return "Built-in default: the same as " + settingName(def.DefaultFrom) + "."
	case boardKey != "" && def.Levels&settings.LevelInstance != 0:
		return "Inherited: the built-in default."
	}
	return "Built-in default."
}

func settingRowIn(areas []settingRows, key string) (settingRow, bool) {
	for _, area := range areas {
		for _, row := range area.Rows {
			if row.Key == key {
				return row, true
			}
		}
	}
	return settingRow{}, false
}

func (c *adminCall) setting() (settings.Def, json.RawMessage, error) {
	key := c.r.PathValue("setting")
	def, _ := settings.Lookup(key)
	typed := strings.TrimSpace(c.form.Get(fieldValue))
	refusal := errs.With(errs.ErrInvalidInput, errs.Details{Field: key, Reason: wholeNumber})
	switch def.Kind {
	case settings.KindDuration:
		ms, ok := millisecondsOf(typed, c.form.Get(fieldUnit))
		if !ok {
			return def, nil, refusal
		}
		return def, json.RawMessage(strconv.FormatInt(ms, 10)), nil
	case settings.KindInt:
		n, err := strconv.ParseInt(typed, 10, 64)
		if err != nil {
			return def, nil, refusal
		}
		return def, json.RawMessage(strconv.FormatInt(n, 10)), nil
	case settings.KindBool:
		if on, err := strconv.ParseBool(typed); err == nil {
			return def, json.RawMessage(strconv.FormatBool(on)), nil
		}
	}
	raw, err := json.Marshal(typed)
	return def, raw, err
}

func (s *Site) saveSetting(c *adminCall) (adminAnswer, error) {
	key, boardKey := c.r.PathValue("setting"), c.r.PathValue("key")
	_, raw, err := c.setting()
	if err != nil {
		return adminAnswer{}, err
	}
	if boardKey == "" {
		_, err = s.deps.Settings.SetInstance(c.r.Context(), c.actor, key, raw)
	} else {
		_, err = s.deps.Settings.SetBoard(c.r.Context(), c.actor, boardKey, key, raw)
	}
	if err != nil {
		return adminAnswer{}, err
	}
	return s.savedSetting(c, "Saved.")
}

func (s *Site) resetSetting(c *adminCall) (adminAnswer, error) {
	if _, err := s.deps.Settings.RemoveBoard(c.r.Context(), c.actor, c.r.PathValue("key"), c.r.PathValue("setting")); err != nil {
		return adminAnswer{}, err
	}
	return s.savedSetting(c, "Reset.")
}

func (s *Site) savedSetting(c *adminCall, done string) (adminAnswer, error) {
	key := c.r.PathValue("setting")
	areas, err := s.settingAreas(c.r, c.actor.Principal, c.r.PathValue("key"))
	if err != nil {
		return adminAnswer{}, err
	}
	var saved savedSetting
	for _, area := range areas {
		for _, row := range area.Rows {
			if row.Key == key {
				saved.Row = row
				saved.Row.Saved = done
			}
			if def, _ := settings.Lookup(row.Key); def.DefaultFrom == key {
				row.Swapped = true
				saved.Followed = append(saved.Followed, row)
			}
		}
	}
	return adminAnswer{target: "#setting-" + key, name: "saved_setting", data: saved}, nil
}

func (s *Site) refusedSetting(c *adminCall, refusal error) (adminAnswer, error) {
	key := c.r.PathValue("setting")
	d, _ := errs.DetailsOf(refusal)
	if contract.CodeOf(refusal) != contract.InvalidInput || d.Field != key || d.Reason == "" {
		return adminAnswer{}, refusal
	}
	areas, err := s.settingAreas(c.r, c.actor.Principal, c.r.PathValue("key"))
	if err != nil {
		return adminAnswer{}, err
	}
	row, ok := settingRowIn(areas, key)
	if !ok {
		return adminAnswer{}, refusal
	}
	def, raw, _ := c.setting()
	row.Problem = settingProblem(def, raw, d.Reason)
	row.Value = c.form.Get(fieldValue)
	if row.Units != nil {
		row.Unit = c.form.Get(fieldUnit)
	}
	return adminAnswer{target: "#setting-" + key, name: "setting", data: row}, nil
}

func detailsOf(b board.Board) boardDetails {
	return boardDetails{Board: b, Path: settingsPathOf(b.Key) + "/details"}
}

func (s *Site) saveBoardDetails(c *adminCall) (adminAnswer, error) {
	name, branch := c.form.Get(fieldBoardName), c.form.Get(fieldDefaultBranch)
	changes := board.Changes{Name: &name, DefaultBranch: &branch}
	if c.form.Has(fieldBoardKey) {
		key := c.form.Get(fieldBoardKey)
		changes.Key = &key
	}
	before := c.r.PathValue("key")
	saved, err := s.deps.Boards.Update(c.r.Context(), c.actor, before, changes)
	if err != nil {
		return adminAnswer{}, err
	}
	if saved.Key != before {
		return adminAnswer{redirect: settingsPathOf(saved.Key)}, nil
	}
	details := detailsOf(saved)
	details.Saved = "Saved."
	return adminAnswer{target: "#board-details", name: "board_details", data: details}, nil
}

func (s *Site) refusedBoardDetails(c *adminCall, refusal error) (adminAnswer, error) {
	problems := fieldProblem(refusal, fieldBoardKey, fieldBoardName, fieldDefaultBranch)
	if problems == nil {
		return adminAnswer{}, refusal
	}
	b, err := s.deps.Boards.Get(c.r.Context(), c.actor.Principal.AccountID, c.r.PathValue("key"))
	if err != nil {
		return adminAnswer{}, err
	}
	if problems[fieldBoardKey] != "" && !b.KeyEditable() {
		return adminAnswer{}, refusal
	}
	details := detailsOf(b)
	details.Problems = problems
	details.Name, details.DefaultBranch = c.form.Get(fieldBoardName), c.form.Get(fieldDefaultBranch)
	if c.form.Has(fieldBoardKey) {
		details.Key = c.form.Get(fieldBoardKey)
	}
	return adminAnswer{target: "#board-details", name: "board_details", data: details}, nil
}
