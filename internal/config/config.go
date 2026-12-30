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
	// SetList, if set, makes the key repeatable: a flag may be given more than
	// once, an environment variable holds a comma-separated list, and SetList
	// replaces the setting with all the values of the highest-precedence source
	// that has any. Set is not used for such a key.
	SetList func(vs []string) error
}

// Load applies, in order, the YAML config file (named by -config or
// <ENVPREFIX>CONFIG), then environment variables <ENVPREFIX><KEY> (upper
// case, dashes as underscores), then flags. fileInto decodes the file into the
// component's config; it should reject unknown fields. getenv and readFile are
// parameters so tests need neither a real environment nor real files.
func Load(name, envPrefix string, keys []Key, args []string, getenv func(string) string,
	readFile func(string) ([]byte, error), fileInto func(*yaml.Decoder) error, usageOut io.Writer) error {

	fromFlags := map[string]string{}
	listFlags := map[string][]string{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(usageOut)
	fs.Func("config", "config file (YAML)", func(v string) error { fromFlags["config"] = v; return nil })
	for _, k := range keys {
		if k.SetList != nil {
			fs.Func(k.Name, k.Usage, func(v string) error {
				listFlags[k.Name] = append(listFlags[k.Name], v)
				return nil
			})
			continue
		}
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
	for _, k := range keys { // reject bad values at parse time
		if vs := listFlags[k.Name]; k.SetList != nil && len(vs) > 0 {
			if err := k.SetList(vs); err != nil {
				return fmt.Errorf("-%s: %w", k.Name, err)
			}
		}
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
		if k.SetList != nil {
			if v := env(k.Name); v != "" {
				if err := k.SetList(splitList(v)); err != nil {
					return fmt.Errorf("%s%s: %w", envPrefix, strings.ToUpper(strings.ReplaceAll(k.Name, "-", "_")), err)
				}
			}
			if vs := listFlags[k.Name]; len(vs) > 0 {
				if err := k.SetList(vs); err != nil {
					return fmt.Errorf("-%s: %w", k.Name, err)
				}
			}
			continue
		}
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

// splitList splits a comma-separated list, dropping empty items.
func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
