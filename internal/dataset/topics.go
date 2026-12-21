// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

// Topic is one GoBMP topic that a dataset holds messages for.
type Topic struct {
	// Name is GoBMP's topic name without its prefix, for example "ls_node".
	Name string
	// Collection is the name of the matching ArangoDB collection in a Jalapeno
	// export, which differs from the topic for the L3VPN topics.
	Collection string
}

// SubjectPrefix is what GoBMP puts before a topic name in its NATS subject
// and Kafka topic.
const SubjectPrefix = "gobmp.parsed."

// Topics returns the GoBMP topics a dataset holds, in the order the dataset
// lists them. It returns a fresh slice, so callers cannot change the set.
func Topics() []Topic {
	return []Topic{
		{"ls_node", "ls_node"},
		{"ls_link", "ls_link"},
		{"ls_prefix", "ls_prefix"},
		{"ls_srv6_sid", "ls_srv6_sid"},
		{"peer", "peer"},
		{"unicast_prefix_v4", "unicast_prefix_v4"},
		{"unicast_prefix_v6", "unicast_prefix_v6"},
		{"l3vpn_v4", "l3vpn_v4_prefix"},
		{"l3vpn_v6", "l3vpn_v6_prefix"},
	}
}

// Subject returns the NATS subject GoBMP publishes a topic on.
func Subject(topic string) string { return SubjectPrefix + topic }

// FileName returns the JSON Lines file name for a topic.
func FileName(topic string) string { return SubjectPrefix + topic + ".jsonl" }
