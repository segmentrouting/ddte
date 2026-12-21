// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ctl

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"

	"gopkg.in/yaml.v3"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// profileFile is the YAML form of a constraint profile for -f.
type profileFile struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	NodeFilter  string   `yaml:"node-filter"`
	LinkFilter  string   `yaml:"link-filter"`
	Cost        string   `yaml:"cost"`
	FlexAlgo    uint32   `yaml:"flex-algo"`
	Waypoints   []string `yaml:"waypoints"`
	Exact       bool     `yaml:"exact"`
}

func (f profileFile) proto() *operatorpb.ConstraintProfile {
	return &operatorpb.ConstraintProfile{
		Name: f.Name, Description: f.Description, NodeFilter: f.NodeFilter, LinkFilter: f.LinkFilter,
		Cost: f.Cost, FlexAlgo: f.FlexAlgo, WaypointNodeKeys: f.Waypoints, Exact: f.Exact,
	}
}

// stringsFlag collects a repeated flag.
type stringsFlag []string

func (s *stringsFlag) String() string     { return fmt.Sprint(*s) }
func (s *stringsFlag) Set(v string) error { *s = append(*s, v); return nil }

func runProfile(ctx context.Context, args []string, o Options) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: profile takes list, get, create or delete", errUsage)
	}
	verb := args[0]
	var c common
	fs := newFlags("profile "+verb, o, &c)
	var pf profileFile
	var file string
	var waypoints stringsFlag
	if verb == "create" {
		fs.StringVar(&file, "f", "", "read the profile from a YAML file")
		fs.StringVar(&pf.Description, "description", "", "what the profile is for")
		fs.StringVar(&pf.NodeFilter, "node-filter", "", "CEL: nodes for which it is false are excluded")
		fs.StringVar(&pf.LinkFilter, "link-filter", "", "CEL: links for which it is false are excluded")
		fs.StringVar(&pf.Cost, "cost", "", "CEL: the link cost (default: the IGP metric)")
		var fa uint
		fs.UintVar(&fa, "flex-algo", 0, "use this Flex-Algo's paths (natural routing) when no filter or cost is given")
		fs.Var(&waypoints, "waypoint", "a node key the path must traverse, in order; repeat for more")
		fs.BoolVar(&pf.Exact, "exact", false, "enforce the path hop by hop (compliance constraints)")
		pos, err := parse(fs, args[1:])
		if err != nil {
			return err
		}
		pf.FlexAlgo = uint32(fa)
		pf.Waypoints = waypoints
		switch {
		case file != "" && len(pos) == 0:
			raw, err := o.ReadFile(file)
			if err != nil {
				return fmt.Errorf("read %s: %w", file, err)
			}
			dec := yaml.NewDecoder(bytes.NewReader(raw))
			dec.KnownFields(true)
			pf = profileFile{}
			if err := dec.Decode(&pf); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		case file == "" && len(pos) == 1:
			pf.Name = pos[0]
		default:
			return fmt.Errorf("%w: profile create takes a NAME or -f FILE", errUsage)
		}
		return profileCall(ctx, o, c, func(cl operatorpb.ConstraintProfileServiceClient) error {
			r, err := cl.CreateConstraintProfile(ctx, &operatorpb.CreateConstraintProfileRequest{Profile: pf.proto()})
			if err != nil {
				return fmt.Errorf("create profile: %w", err)
			}
			if c.output == "json" {
				return printOne(o.Out, r.GetProfile())
			}
			_, _ = fmt.Fprintf(o.Out, "profile %s created\n", r.GetProfile().GetName())
			for _, w := range r.GetWarnings() {
				_, _ = fmt.Fprintf(o.Err, "warning: %s\n", w)
			}
			return nil
		})
	}

	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	switch verb {
	case "list":
		if len(pos) != 0 {
			return fmt.Errorf("%w: profile list takes no arguments", errUsage)
		}
		return profileCall(ctx, o, c, func(cl operatorpb.ConstraintProfileServiceClient) error {
			r, err := cl.ListConstraintProfiles(ctx, &operatorpb.ListConstraintProfilesRequest{})
			if err != nil {
				return fmt.Errorf("list profiles: %w", err)
			}
			ps := r.GetProfiles()
			sort.Slice(ps, func(i, j int) bool { return ps[i].GetName() < ps[j].GetName() })
			if c.output == "json" {
				return printList(o.Out, ps)
			}
			rows := make([][]string, 0, len(ps))
			for _, p := range ps {
				fa := "-"
				if p.GetFlexAlgo() != 0 {
					fa = strconv.Itoa(int(p.GetFlexAlgo()))
				}
				rows = append(rows, []string{p.GetName(), fa, dash(p.GetNodeFilter()), dash(p.GetLinkFilter()), dash(p.GetCost()), dash(p.GetDescription())})
			}
			table(o.Out, []string{"NAME", "FLEX-ALGO", "NODE-FILTER", "LINK-FILTER", "COST", "DESCRIPTION"}, rows)
			return nil
		})
	case "get":
		if len(pos) != 1 {
			return fmt.Errorf("%w: profile get takes one NAME", errUsage)
		}
		return profileCall(ctx, o, c, func(cl operatorpb.ConstraintProfileServiceClient) error {
			r, err := cl.GetConstraintProfile(ctx, &operatorpb.GetConstraintProfileRequest{Name: pos[0]})
			if err != nil {
				return fmt.Errorf("get profile: %w", err)
			}
			// A profile is a handful of fields; JSON reads fine either way.
			return printOne(o.Out, r.GetProfile())
		})
	case "delete":
		if len(pos) != 1 {
			return fmt.Errorf("%w: profile delete takes one NAME", errUsage)
		}
		return profileCall(ctx, o, c, func(cl operatorpb.ConstraintProfileServiceClient) error {
			if _, err := cl.DeleteConstraintProfile(ctx, &operatorpb.DeleteConstraintProfileRequest{Name: pos[0]}); err != nil {
				return fmt.Errorf("delete profile: %w", err)
			}
			_, _ = fmt.Fprintf(o.Out, "profile %s deleted\n", pos[0])
			return nil
		})
	}
	return fmt.Errorf("%w: unknown profile verb %q", errUsage, verb)
}

func profileCall(_ context.Context, o Options, c common, f func(operatorpb.ConstraintProfileServiceClient) error) error {
	conn, closeConn, err := connect(o, c, c.platform)
	if err != nil {
		return err
	}
	defer closeConn()
	return f(operatorpb.NewConstraintProfileServiceClient(conn))
}
