//go:build !linux

package dropmail

import (
	"context"
	"errors"
)

// SendSignInCode is only supported inside Linux Firecracker guests on Drop.
func SendSignInCode(_ context.Context, _ string) error {
	return errors.New("drop sign-in email requires Linux Firecracker guest (use --local on desktop)")
}
