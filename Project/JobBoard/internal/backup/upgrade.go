package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"
)

type PreUpgrade struct {
	Now func() time.Time

	location location
	taken    bool
	started  time.Time
	finished time.Time
	path     string
	schema   int64
	contents contents
}

func NewPreUpgrade(dataDir, root string) *PreUpgrade {
	return &PreUpgrade{Now: time.Now, location: location{dataDir: dataDir, root: root}}
}

func (p *PreUpgrade) Take(ctx context.Context, schemaVersion int64) error {
	if err := p.take(ctx); err != nil {
		return fmt.Errorf("backup: take the pre-upgrade backup in %s: %w", p.location.root, err)
	}
	p.schema = schemaVersion
	p.finished = p.Now()
	p.taken = true
	return nil
}

func (p *PreUpgrade) take(ctx context.Context) error {
	earlier, earlierPath, err := p.location.newest(KindPreUpgrade)
	if err != nil {
		return err
	}
	var earlierSums []byte
	if earlierPath != "" {
		earlierSums, err = readSums(earlierPath)
		if errors.Is(err, fs.ErrNotExist) {
			err = p.location.remove(earlierPath)
		}
		if err != nil {
			return err
		}
	}
	p.started, p.path = p.location.free(p.Now(), KindPreUpgrade)
	if p.contents, err = p.location.write(ctx, p.path); err != nil {
		return err
	}
	if !bytes.Equal(earlierSums, p.contents.sums) {
		return nil
	}
	if err := p.location.remove(p.path); err != nil {
		return err
	}
	p.started, p.path = earlier, earlierPath
	return nil
}
