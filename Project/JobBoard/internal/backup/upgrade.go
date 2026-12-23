package backup

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"
)

type PreUpgrade struct {
	Now func() time.Time

	location location
	taken    string
}

func NewPreUpgrade(dataDir, root string) *PreUpgrade {
	return &PreUpgrade{Now: time.Now, location: location{dataDir: dataDir, root: root}}
}

func (p *PreUpgrade) Take(ctx context.Context) error {
	now := p.Now()
	earlier, unreadable := p.location.preUpgrades(now)
	_, path := p.location.free(now, KindPreUpgrade)
	c, err := p.location.write(ctx, path)
	if err != nil {
		return fmt.Errorf("backup: take the pre-upgrade backup in %s: %w", p.location.root, err)
	}
	p.taken = path
	if unreadable != nil {
		return nil
	}
	if i := slices.IndexFunc(earlier, func(f folder) bool { return f.intactCopyOf(c) }); i >= 0 {
		p.taken = earlier[i].path
		_ = p.location.remove(path)
	}
	return nil
}

func (p *PreUpgrade) Taken() string {
	return p.taken
}

func (f folder) intactCopyOf(c contents) bool {
	if !bytes.Equal(f.sums, c.sums) {
		return false
	}
	_, err := verify(f.path)
	return err == nil
}
