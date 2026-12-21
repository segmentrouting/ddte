// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package config loads a component's settings from a config file, the
// environment and command-line flags, in increasing order of precedence.
package config

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"strings"

	"gopkg.in/yaml.v3"
)

// Key is one setting.
type Key struct {
	Name  string
	Usage string
	// Boolean means a bare -name sets it to true.
	Boolean bool
	// Set parses a string value into the component's config.
	Set func(v string) error
}

// Load applies, in order, the YAML config file (named by -config or
// <ENVPREFIX>CONFIG), then environment variables <ENVPREFIX><KEY> (upper
// case, dashes as underscores), then flags. fileInto decodes the file into the
// component's config; it should reject unknown fields. getenv and readFile are
// parameters so tests need neither a real environment nor real files.
func Load(name, envPrefix string, keys []Key, args []string, getenv func(string) string,
	readFile func(string) ([]byte, error), fileInto func(*yaml.Decoder) error, usageOut io.Writer) error {

	fromFlags := map[string]string{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(usageOut)
	fs.Func("config", "config file (YAML)", func(v string) error { fromFlags["config"] = v; return nil })
	for _, k := range keys {
		record := func(v string) error {
			if err := k.Set(v); err != nil { // reject bad values at parse time
				return err
			}
			fromFlags[k.Name] = v
			return nil
		}
		if k.Boolean {
			fs.BoolFunc(k.Name, k.Usage, record)
			continue
		}
		fs.Func(k.Name, k.Usage, record)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}

	env := func(key string) string { return getenv(envPrefix + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))) }
	path := fromFlags["config"]
	if path == "" {
		path = env("config")
	}
	if path != "" {
		b, err := readFile(path)
		if err != nil {
			return err
		}
		if err := fileInto(yaml.NewDecoder(bytes.NewReader(b))); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	// Flags were applied once to check them; apply again after the file and
	// environment so they win.
	for _, k := range keys {
		if v := env(k.Name); v != "" {
			if err := k.Set(v); err != nil {
				return fmt.Errorf("%s%s: %w", envPrefix, strings.ToUpper(strings.ReplaceAll(k.Name, "-", "_")), err)
			}
		}
		if v, ok := fromFlags[k.Name]; ok {
			if err := k.Set(v); err != nil {
				return fmt.Errorf("-%s: %w", k.Name, err)
			}
		}
	}
	return nil
}

// IsLoopback is true only for an explicit loopback address or localhost; an
// empty host means all interfaces.
func IsLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
