//go:build !linux

package main

type profile struct {
	dir string
}

func isolateProfile(func(error)) (*profile, error) {
	return nil, errUnsupported
}

func (p *profile) remove() error { return nil }
