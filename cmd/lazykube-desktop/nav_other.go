//go:build !(linux && cgo && gtk3)

package main

import (
	"errors"
	"unsafe"
)

var errUnsupported = errors.New("plataforma sem validacao de seguranca: so Linux com GTK3 e WebKit2GTK 4.1 nesta entrega")

func installNavigationGuard(unsafe.Pointer) error {
	return errUnsupported
}

func platformSupported() error {
	return errUnsupported
}
