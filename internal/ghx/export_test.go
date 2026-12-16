package ghx

import (
	"errors"
	"os"
	"time"
)

// FailPersist makes p fail to keep each write's end in its lock file after
// emptying it, as a disk that fills up mid-write would.
func FailPersist(p *Pacer) {
	p.persist = func(f *os.File, _ time.Time) error {
		_ = f.Truncate(0)
		return errors.New("no space left on device")
	}
}
