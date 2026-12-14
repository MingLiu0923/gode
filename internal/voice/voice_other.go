//go:build !darwin

package voice

import "context"

const Supported = false

func Run(context.Context, <-chan struct{}, func(Status)) (string, error) { return "", ErrUnsupported }
