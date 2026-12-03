//go:build !linux

package main

type profile struct {
	dir string
}

func isolateProfile() (*profile, error) {
	return nil, errUnsupported
}

func (p *profile) remove() {}
