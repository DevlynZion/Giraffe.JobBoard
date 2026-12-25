package repoinit

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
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

	dir      string
	install  *installation
	declined []string
}

type installation struct {
	config         fileState
	previous, next record
}

type planner struct {
	repo      repository
	config    fileState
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
		p.removeConfig()
		return nil
	})
}

func (p Plan) Empty() bool {
	return len(p.Operations) == 0
}

func (p Plan) NeedsConfirmation() []Operation {
	return slices.DeleteFunc(slices.Clone(p.Operations), func(op Operation) bool { return op.Conflict == ConflictNone })
}

func (p Plan) Without(paths ...string) (Plan, error) {
	p.declined = slices.Concat(p.declined, paths)
	p.Operations = slices.DeleteFunc(slices.Clone(p.Operations), func(op Operation) bool {
		return slices.Contains(paths, op.Path) || (p.install != nil && op.Path == ConfigPath)
	})
	if p.install == nil || slices.Contains(p.declined, ConfigPath) {
		return p, nil
	}
	op, changed, err := p.install.configOperation(p.declined)
	if err != nil {
		return Plan{}, fmt.Errorf("repoinit: %w", err)
	}
	if changed {
		p.Operations = append(p.Operations, op)
	}
	return p, nil
}

func (i installation) configOperation(declined []string) (Operation, bool, error) {
	next := i.next.withDeclined(i.previous, declined)
	body, err := next.body()
	if err != nil {
		return Operation{}, false, err
	}
	return fileOperation(ConfigPath, body, next.IntegrationVersion, i.config)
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
	recorded, err := parseRecord(state)
	if err != nil {
		return Plan{}, fmt.Errorf("repoinit: %w", err)
	}
	p := &planner{repo: repo, config: state, templates: templates, recorded: recorded, plan: Plan{dir: dir}}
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
	p.plan.install = &installation{config: p.config, previous: p.recorded, next: next}
	op, changed, err := p.plan.install.configOperation(nil)
	if changed {
		p.plan.Operations = append(p.plan.Operations, op)
	}
	return err
}

func (p *planner) add(name string, action Action, conflict Conflict, before, after fileState) {
	p.plan.Operations = append(p.plan.Operations, Operation{Path: name, Action: action, Conflict: conflict, before: before, after: after})
}

func (p *planner) writeFile(name, body, version string) error {
	before, err := p.repo.read(name)
	if err != nil {
		return err
	}
	op, changed, err := fileOperation(name, body, version, before)
	if changed {
		p.plan.Operations = append(p.plan.Operations, op)
	}
	return err
}

func fileOperation(name, body, version string, before fileState) (op Operation, changed bool, err error) {
	sealed, err := seal(name, body, version)
	if err != nil {
		return Operation{}, false, fmt.Errorf("%s: %w", name, err)
	}
	after := fileState{exists: true, content: []byte(sealed), mode: 0o644}
	if usesCRLF(name) {
		after.content = []byte(toCRLF(sealed))
	}
	if before.exists {
		after.mode = before.mode
	}
	if strings.HasPrefix(sealed, "#!") {
		after.mode = executable(after.mode)
	}
	op = Operation{Path: name, Action: ActionCreate, before: before, after: after}
	if !before.exists {
		return op, true, nil
	}
	current := toLF(string(before.content))
	op.Action, op.Conflict = ActionUpdate, conflictOf(name, current)
	return op, current != sealed, nil
}

func executable(mode fs.FileMode) fs.FileMode {
	return mode | (mode&0o444)>>2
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
	conflict := ConflictNone
	created := !before.exists
	if ok {
		conflict = p.sectionConflict(t.Path, found)
	} else if managed, intact := inspect(t.Path, toLF(text)); managed {
		text, created = "", true
		if !intact {
			conflict = ConflictModified
		}
	}
	changed, err := upsertSection(t.Path, text, t.body())
	if err != nil {
		return err
	}
	if created {
		changed += "\n"
	}
	after := fileState{exists: true, content: []byte(changed), mode: 0o644}
	if before.exists {
		after.mode = before.mode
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
	names := map[string]string{}
	list := func(name string, kind Kind) {
		key := strings.ToLower(name)
		if wanted[key] || key == strings.ToLower(ConfigPath) || checkPath(name) != nil {
			return
		}
		if _, listed := names[key]; !listed {
			names[key], kinds[name] = name, kind
		}
	}
	for _, t := range p.templates {
		list(t.Path, t.Kind)
	}
	for _, name := range p.recorded.Files {
		list(name, KindFile)
	}
	for _, name := range slices.Sorted(maps.Keys(p.recorded.Sections)) {
		list(name, KindSection)
	}
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		err := p.removeManaged(name, kinds[name])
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
	if p.recorded.lists(name) {
		p.plan.Kept = append(p.plan.Kept, name)
	}
}

func (p *planner) removeManaged(name string, expected Kind) error {
	before, err := p.repo.read(name)
	if err != nil || !before.exists {
		return err
	}
	text := string(before.content)
	conflict := conflictOf(name, toLF(text))
	if expected == KindFile && conflict != ConflictUnmanaged {
		p.add(name, ActionRemove, conflict, before, fileState{})
		return nil
	}
	if !isText(before.content) {
		return fmt.Errorf("%s: %w", name, ErrNotText)
	}
	if _, err := commentStyleOf(name); err != nil {
		p.keep(name)
		return nil
	}
	found, ok, err := findSection(name, text)
	switch {
	case err != nil:
		return err
	case ok:
		p.removeSection(name, before, found)
	case conflict != ConflictUnmanaged:
		p.add(name, ActionRemove, conflict, before, fileState{})
	case expected == KindFile:
		p.keep(name)
	}
	return nil
}

func (p *planner) removeSection(name string, before fileState, found section) {
	text := string(before.content)
	var after fileState
	rest := cutSection(text, found)
	if found.end == len(text) || (rest != "" && rest != byteOrder) {
		after = fileState{exists: true, content: []byte(rest), mode: before.mode}
	}
	p.add(name, ActionRemoveSection, p.sectionConflict(name, found), before, after)
}

func (p *planner) removeConfig() {
	if p.config.exists {
		p.add(ConfigPath, ActionRemove, conflictOf(ConfigPath, toLF(string(p.config.content))), p.config, fileState{})
	}
}
