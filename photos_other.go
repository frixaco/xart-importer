//go:build !darwin

package main

import (
	"errors"
	"fmt"
)

const hasPhotos = false

type importItem struct {
	Path  string `json:"path"`
	Video bool   `json:"video"`
}

func importHidden([]importItem, string) ([]string, error) {
	return nil, errors.New("Photos needs macOS")
}

func startHelium(port int) (bool, error) {
	return false, fmt.Errorf("start Helium with --remote-debugging-port=%d, then run this again", port)
}
