// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Manifest records what a correct load of a dataset must produce: how many
// messages each topic holds, and the model counts a topology built from them
// must match. The topology service's tests assert against it.
type Manifest struct {
	// Dataset is the dataset's name, the same as its directory.
	Dataset string `yaml:"dataset"`
	// Topics is the message count per GoBMP topic, which is the line count of
	// the topic's JSON Lines file.
	Topics map[string]int `yaml:"topics"`
	// Model holds counts derived from the messages.
	Model ModelCounts `yaml:"model"`
}

// LinkCounts is a link count per multi-topology ID.
type LinkCounts struct {
	// MT0 is the IPv4 (default) topology, MT2 the IPv6 one.
	MT0 int `yaml:"mt0"`
	MT2 int `yaml:"mt2"`
}

// PeerCounts counts BGP peer messages.
type PeerCounts struct {
	Total int `yaml:"total"`
	// IBGP is the number of sessions whose two ASNs are equal.
	IBGP int `yaml:"ibgp"`
}

// ModelCounts are the counts the brief lists as expected model counts. They
// are computed straight from the messages by simple rules, independent of the
// topology service, so they can check it.
type ModelCounts struct {
	// IGPRouters is the number of distinct (domain_id, igp_router_id) among
	// ls_node messages: a router running two IS-IS levels sends two messages
	// and is one router.
	IGPRouters int `yaml:"igp_routers"`
	// ISISLinks is the number of directed IS-IS links per multi-topology ID.
	ISISLinks LinkCounts `yaml:"isis_links"`
	// ISISLinksWithoutDelay is the number of IS-IS links with no measured
	// delay. A missing delay is absent, not zero.
	ISISLinksWithoutDelay int `yaml:"isis_links_without_delay"`
	// EPEPeeringLinks is the number of BGP-LS links of protocol BGP.
	EPEPeeringLinks int `yaml:"epe_peering_links"`
	// SRv6SIDsByAlgorithm is the number of ls_srv6_sid messages per Flex-Algo
	// algorithm, taken from each message's endpoint behavior.
	SRv6SIDsByAlgorithm map[int]int `yaml:"srv6_sids_by_algorithm"`
	// BGPNodes is the number of external BGP speakers: the endpoints of eBGP
	// sessions whose ASN is not the IGP domain's own.
	BGPNodes int `yaml:"bgp_nodes"`
	// Peers counts BGP peer messages.
	Peers PeerCounts `yaml:"peers"`
}

// LoadManifest reads a manifest file.
func LoadManifest(path string) (Manifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	dec := yaml.NewDecoder(bytesReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// TopicCounts returns the number of messages in each topic's JSON Lines file
// under dir.
func TopicCounts(dir string) (map[string]int, error) {
	counts := map[string]int{}
	for _, t := range Topics() {
		n := 0
		err := EachMessage(filepath.Join(dir, FileName(t.Name)), func([]byte) error { n++; return nil })
		if err != nil {
			return nil, fmt.Errorf("topic %s: %w", t.Name, err)
		}
		counts[t.Name] = n
	}
	return counts, nil
}
