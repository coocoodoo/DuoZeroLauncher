//go:build !linux

package main

import "errors"

func newUinput(name string, keys, rels []int) (deskSink, error) {
	return nil, errors.New("no virtual keyboard on this system")
}
