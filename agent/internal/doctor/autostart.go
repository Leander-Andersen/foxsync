package doctor

import (
	"foxsync/internal/paths"
	"foxsync/internal/service"
)

func autostartState(env paths.Env, goos string, taskQuery func() (string, error)) (on, off string) {
	return service.AutostartState(env, goos, taskQuery)
}
