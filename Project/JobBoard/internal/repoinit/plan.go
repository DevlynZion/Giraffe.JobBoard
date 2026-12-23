package repoinit

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

type Action string

const (
	ActionCreate        Action = "create"
	ActionUpdate        Action = "update"
	ActionUpsertSection Action = "update section"
	ActionRemove        Action = "remove"
	ActionRemoveSection Action = "remove section"
)

type Conflict string

const (
	ConflictNone      Conflict = ""
	ConflictModified  Conflict = "modified"
	ConflictUnmanaged Conflict = "not managed by JobBoard"
)

type Operation struct {
	Path     string
	Action   Action
	Conflict Conflict

	before fileState
	after  fileState
}

type Plan struct {
	Operations []Operation
	Kept       []string

	dir string
}

type planner struct {
	repo      repository
	templates []Template
	recorded  record
	plan      Plan
}

func PlanInstall(dir string, templates []Template, config Config) (Plan, error) {
	config, err := config.normalized()
	if err != nil {
		return Plan{}, err
	}
	for _, agent := range config.Agents {
		if agent == CommonProduct || !hasProduct(templates, agent) {
			return Plan{}, fmt.Errorf("repoinit: this version has no integration for the agent product %q", agent)
		}
	}
	return buildPlan(dir, templates, func(p *planner) error { return p.install(config) })
}

func PlanRemove(dir string, templates []Template) (Plan, error) {
	return buildPlan(dir, templates, func(p *planner) error {
		if err := p.removeExcept(nil); err != nil {
			return err
		}
		return p.removeConfig()
	})
}

func (p Plan) Empty() bool {
	return len(p.Operations) == 0
}

func (p Plan) NeedsConfirmation() []Operation {
	return slices.DeleteFunc(slices.Clone(p.Operations), func(op Operation) bool { return op.Conflict == ConflictNone })
}

func (p Plan) Without(paths ...string) Plan {
	p.Operations = slices.DeleteFunc(slices.Clone(p.Operations), func(op Operation) bool { return slices.Contains(paths, op.Path) })
	return p
}

func buildPlan(dir string, templates []Template, build func(*planner) error) (plan Plan, err error) {
	if err := checkTemplates(templates); err != nil {
		return Plan{}, err
	}
	repo, err := openRepository(dir)
	if err != nil {
		return Plan{}, err
	}
	defer func() { err = errors.Join(err, repo.Close()) }()
	state, err := repo.read(ConfigPath)
	if err != nil {
		return Plan{}, fmt.Errorf("repoinit: %w", err)
	}
	p := &planner{repo: repo, templates: templates, recorded: parseRecord(state), plan: Plan{dir: dir}}
	if err := build(p); err != nil {
		return Plan{}, fmt.Errorf("repoinit: %w", err)
	}
	return p.plan, nil
}

func (p *planner) install(config Config) error {
	next := record{Config: config, Files: []string{}, Sections: map[string]string{}}
	wanted := map[string]bool{}
	for _, t := range p.templates {
		if t.Product != CommonProduct && !slices.Contains(config.Agents, t.Product) {
			continue
		}
		wanted[strings.ToLower(t.Path)] = true
		var err error
		if t.Kind == KindSection {
			next.Sections[t.Path] = hashOf(t.body())
			err = p.upsertSection(t)
		} else {
			next.Files = append(next.Files, t.Path)
			err = p.writeFile(t.Path, t.body(), config.IntegrationVersion)
		}
		if err != nil {
			return err
		}
	}
	if err := p.removeExcept(wanted); err != nil {
		return err
	}
	slices.Sort(next.Files)
	body, err := next.body()
	if err != nil {
		return err
	}
	return p.writeFile(ConfigPath, body, config.IntegrationVersion)
}

func (p *planner) add(name string, action Action, conflict Conflict, before, after fileState) {
	p.plan.Operations = append(p.plan.Operations, Operation{Path: name, Action: action, Conflict: conflict, before: before, after: after})
}

func (p *planner) writeFile(name, body, version string) error {
	sealed, err := seal(name, body, version)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	before, err := p.repo.read(name)
	if err != nil {
		return err
	}
	after := fileState{exists: true, content: []byte(sealed), mode: 0o644}
	if usesCRLF(name) {
		after.content = []byte(toCRLF(sealed))
	}
	if strings.HasPrefix(sealed, "#!") {
		after.mode = 0o755
	}
	if !before.exists {
		p.add(name, ActionCreate, ConflictNone, before, after)
		return nil
	}
	current := toLF(string(before.content))
	if current == sealed {
		return nil
	}
	after.mode |= before.mode
	p.add(name, ActionUpdate, conflictOf(name, current), before, after)
	return nil
}

func conflictOf(name, current string) Conflict {
	managed, intact := inspect(name, current)
	switch {
	case !managed:
		return ConflictUnmanaged
	case !intact:
		return ConflictModified
	}
	return ConflictNone
}

func (p *planner) upsertSection(t Template) error {
	before, err := p.repo.read(t.Path)
	if err != nil {
		return err
	}
	if !isText(before.content) {
		return fmt.Errorf("%s: %w", t.Path, ErrNotText)
	}
	text := string(before.content)
	found, ok, err := findSection(t.Path, text)
	if err != nil || (ok && found.body == t.body()) {
		return err
	}
	after := fileState{exists: true, mode: 0o644}
	if before.exists {
		after.mode = before.mode
	}
	changed, err := upsertSection(t.Path, text, t.body())
	if err != nil {
		return err
	}
	after.content = []byte(changed)
	conflict := ConflictNone
	if ok {
		conflict = p.sectionConflict(t.Path, found)
	}
	p.add(t.Path, ActionUpsertSection, conflict, before, after)
	return nil
}

func (p *planner) sectionConflict(name string, found section) Conflict {
	if p.recorded.Sections[name] == hashOf(found.body) || slices.ContainsFunc(p.templates, func(t Template) bool {
		return t.Kind == KindSection && t.Path == name && t.body() == found.body
	}) {
		return ConflictNone
	}
	return ConflictModified
}

func (p *planner) removeExcept(wanted map[string]bool) error {
	kinds := map[string]Kind{}
	for name := range p.recorded.Sections {
		kinds[name] = KindSection
	}
	for _, name := range p.recorded.Files {
		kinds[name] = KindFile
	}
	for _, t := range p.templates {
		kinds[t.Path] = t.Kind
	}
	names := make([]string, 0, len(kinds))
	for name := range kinds {
		if !wanted[strings.ToLower(name)] && !strings.EqualFold(name, ConfigPath) && checkPath(name) == nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		remove := p.removeFile
		if kinds[name] == KindSection {
			remove = p.removeSection
		}
		err := remove(name)
		if errors.Is(err, ErrUnsafePath) || errors.Is(err, ErrNotText) {
			p.keep(name)
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *planner) keep(name string) {
	_, isSection := p.recorded.Sections[name]
	if isSection || slices.Contains(p.recorded.Files, name) {
		p.plan.Kept = append(p.plan.Kept, name)
	}
}

func (p *planner) removeFile(name string) error {
	before, err := p.repo.read(name)
	if err != nil || !before.exists {
		return err
	}
	conflict := conflictOf(name, toLF(string(before.content)))
	if conflict == ConflictUnmanaged {
		p.keep(name)
		return nil
	}
	p.add(name, ActionRemove, conflict, before, fileState{})
	return nil
}

func (p *planner) removeSection(name string) error {
	before, err := p.repo.read(name)
	if err != nil || !before.exists {
		return err
	}
	if !isText(before.content) {
		return fmt.Errorf("%s: %w", name, ErrNotText)
	}
	text := string(before.content)
	if _, err := commentStyleOf(name); err != nil {
		p.keep(name)
		return nil
	}
	found, ok, err := findSection(name, text)
	if err != nil || !ok {
		return err
	}
	var after fileState
	if rest := cutSection(text, found); rest != "" && rest != byteOrder {
		after = fileState{exists: true, content: []byte(rest), mode: before.mode}
	}
	p.add(name, ActionRemoveSection, p.sectionConflict(name, found), before, after)
	return nil
}

func (p *planner) removeConfig() error {
	before, err := p.repo.read(ConfigPath)
	if err != nil || !before.exists {
		return err
	}
	p.add(ConfigPath, ActionRemove, conflictOf(ConfigPath, toLF(string(before.content))), before, fileState{})
	return nil
}
