// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const maxInputSize = 64 << 10

func readInput(flag, path string, in io.Reader, interactive func(io.Reader) bool) (string, error) {
	value, err := readRawInput(flag, path, in, interactive)
	return strings.TrimSpace(value), err
}

func readRawInput(flag, path string, in io.Reader, interactive func(io.Reader) bool) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", exit.New(exit.CodeUsage, flag+" cannot be empty; name a file, or - for stdin")
	}
	src, label := in, "stdin"
	if path == "-" {
		if interactive(in) {
			given := flag + " -"
			if strings.HasSuffix(flag, "-stdin") {
				given = flag
			}
			return "", exit.New(exit.CodeUsage, given+" reads a pipe, not a terminal; pipe it in, or use a file")
		}
	} else {
		file, err := os.Open(path)
		if err != nil {
			return "", exit.Wrap(exit.CodeUsage, fmt.Errorf("read %s %s: %w", flag, path, err))
		}
		defer file.Close()
		src, label = file, path
	}
	data, err := io.ReadAll(io.LimitReader(src, maxInputSize+1))
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s %s: %w", flag, label, err))
	}
	if len(data) > maxInputSize {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("%s %s is larger than %d KiB; is it the right file?", flag, label, maxInputSize>>10))
	}
	value := string(data)
	if strings.TrimSpace(value) == "" {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("%s %s is empty", flag, label))
	}
	return value, nil
}

type oneTimeSecretFile struct {
	flag, path string
	file       *os.File
	done       bool
}

func checkNewSecretFile(flag, path, what string) error {
	if strings.TrimSpace(path) == "" {
		return exit.New(exit.CodeUsage, flag+" cannot be empty")
	}
	if _, err := os.Lstat(path); err == nil {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s already exists; the %s is written only to a new file", path, what))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("check %s: %w", flag, err))
	}
	return nil
}

func createSecretFile(flag, path string) (*oneTimeSecretFile, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("create %s: %w", flag, err))
	}
	return &oneTimeSecretFile{flag: flag, path: path, file: file}, nil
}

func (o *oneTimeSecretFile) write(secret string) error {
	o.done = true
	_, err := io.WriteString(o.file, secret)
	if cerr := o.file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(o.path)
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", o.path, err))
	}
	return nil
}

func (o *oneTimeSecretFile) discard() {
	if o == nil || o.done {
		return
	}
	o.done = true
	_ = o.file.Close()
	_ = os.Remove(o.path)
}
