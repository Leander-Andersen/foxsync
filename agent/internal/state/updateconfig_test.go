package state

import (
	"fmt"
	"sync"
	"testing"

	"foxsync/internal/paths"
)

func TestUpdateConfigDoesNotLoseConcurrentChanges(t *testing.T) {
	dir := t.TempDir()
	st := &State{Env: paths.Env{ConfigDir: dir + "/cfg", DataDir: dir + "/data"}}
	const n = 24
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// each goroutine is its own State value, like separate processes would be
			s := &State{Env: st.Env}
			if _, err := s.UpdateConfig(func(c *Config) error {
				c.SetMapping(Mapping{Path: fmt.Sprintf("/p/%d", i), LogicalID: fmt.Sprintf("id%d", i)})
				return nil
			}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	c, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Mappings) != n {
		t.Fatalf("%d of %d mappings survived", len(c.Mappings), n)
	}
}
