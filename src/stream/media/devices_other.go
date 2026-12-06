//go:build !linux

package media

import (
	"context"
	"errors"
)

type Device struct{ ID, Name string }

func Cameras() ([]Device, error) {
	return nil, errors.New("streaming v1 camera capture supports Linux only")
}
func Microphones(context.Context) ([]Device, error) {
	return nil, errors.New("streaming v1 microphone capture supports Linux only")
}
