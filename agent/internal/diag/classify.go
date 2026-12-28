package diag

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"

	"foxsync/internal/api"
)

// Classify turns an error into a code of the closed list. The error's text is read here and goes nowhere else.
func Classify(err error) Code {
	var ae *api.APIError
	var ue *url.Error
	var ne net.Error
	var pe *fs.PathError
	var le *os.LinkError
	var blocked interface{ Blocked() bool }
	if err == nil {
		return CodeOther
	}
	if c, ok := osCode(err); ok {
		return c
	}
	switch {
	case errors.As(err, &blocked) && blocked.Blocked():
		return CodeBlocked
	case api.IsAccountDisabled(err):
		return CodeAccountDisabled
	case api.IsRejected(err):
		return CodeLoginRefused
	case api.IsAgentTooOld(err):
		return CodeTooOld
	case errors.As(err, &ae):
		switch {
		case ae.Code == "quota_exceeded":
			return CodeQuota
		case ae.Status >= 500:
			return CodeServerError
		}
		return CodeRefused
	case errors.Is(err, syscall.ENOSPC):
		return CodeDiskFull
	case errors.Is(err, fs.ErrPermission):
		return CodeNoPermission
	case errors.Is(err, context.DeadlineExceeded):
		return CodeTimeout
	}
	// database errors come as text from SQLite, the download checks from the updater
	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "database is locked") || strings.Contains(s, "sqlite_busy"):
		return CodeDBLocked
	case strings.Contains(s, "malformed") && strings.Contains(s, "database"), strings.Contains(s, "file is not a database"):
		return CodeDBDamaged
	case strings.Contains(s, "database or disk is full"):
		return CodeDiskFull
	case strings.Contains(s, "download size") || strings.Contains(s, "download sha256") || strings.Contains(s, "download is not"):
		return CodeBadDownload
	case !errors.As(err, &ue) && (errors.As(err, &pe) || errors.As(err, &le)): // a system error number is a net.Error too
		if errors.Is(err, fs.ErrNotExist) {
			return CodeFileMissing
		}
		return CodeOther
	case errors.As(err, &ue) || errors.As(err, &ne):
		if errors.As(err, &ne) && ne.Timeout() {
			return CodeTimeout
		}
		return CodeOffline
	case errors.Is(err, fs.ErrNotExist):
		return CodeFileMissing
	}
	return CodeOther
}

// ClassifyUpdate is Classify for a step of an update: the file that is missing there is the program itself.
func ClassifyUpdate(err error) Code {
	if c := Classify(err); c != CodeFileMissing {
		return c
	}
	return CodeProgramMissing
}
