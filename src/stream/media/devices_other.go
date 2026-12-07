//go:build !linux && !windows

package media

import (
	"context"
	"errors"
)

type Device struct{ ID, Name string }

func Cameras() ([]Device, error) {
	return nil, errors.New("streaming camera capture supports Linux and Windows")
}
func Microphones(context.Context) ([]Device, error) {
	return nil, errors.New("streaming microphone capture supports Linux and Windows")
}
