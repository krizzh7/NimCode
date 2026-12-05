// Package project loads workspace-level instructions for the agent.
package project

import (
	"fmt"
	"os"
	"path/filepath"
)

// FileName is the preferred instruction file.
const FileName = "NIMCODE.md"

// Candidates are read in order; the first present wins.
var Candidates = []string{FileName, "AGENTS.md"}

// MaxBytes bounds how much instruction text is injected.
const MaxBytes = 32 << 10

// Load returns the instruction text and the file it came from.
func Load(root string) (text, name string, err error) {
	for _, candidate := range Candidates {
		p := filepath.Join(root, candidate)
		data, rerr := os.ReadFile(p)
		if rerr == nil {
			if len(data) > MaxBytes {
				data = data[:MaxBytes]
			}
			return string(data), candidate, nil
		}
		if !os.IsNotExist(rerr) {
			return "", "", rerr
		}
	}
	return "", "", nil
}

const template = `# NimCode project instructions

NimCode reads this file at startup and follows it in this workspace.

## Build and test

- Build:
- Test:

## Conventions

-

## Do not touch

-
`

// WriteTemplate creates NIMCODE.md and refuses to overwrite an existing file.
func WriteTemplate(root string) (string, error) {
	p := filepath.Join(root, FileName)
	if _, err := os.Stat(p); err == nil {
		return p, fmt.Errorf("%s already exists", p)
	} else if !os.IsNotExist(err) {
		return p, err
	}
	if err := os.WriteFile(p, []byte(template), 0o644); err != nil {
		return p, err
	}
	return p, nil
}
