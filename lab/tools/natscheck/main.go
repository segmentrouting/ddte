// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command natscheck checks the access rules of a NATS server that the compose
// stack and the Helm chart start, from outside. The two smoke tests run it
// with goBMP enabled. It prints one line per check and exits 1 if any fails.
//
//	natscheck -url tls://127.0.0.1:4222 -ca ca.pem -check no-certificate
//	natscheck -url tls://127.0.0.1:4222 -ca ca.pem \
//	    -cert client.pem -key client.key -gobmp-cert gobmp.pem -gobmp-key gobmp.key \
//	    -stream-subject gobmp.raw -check gobmp
//
// no-certificate: a client that presents no certificate must be refused.
//
// gobmp: the goBMP certificate may publish under gobmp.> and read the goBMP
// stream, and nothing else. The -cert and -key of the DDTE components listen
// on the other side, so an allowed publish is seen arriving and a refused one
// is seen as the server's permission error. With -stream-subject, the goBMP
// stream must also list that subject, which shows goBMP could update the
// stream to add its subjects.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/segmentrouting/ddte/internal/natsconn"
)

// wait is how long a check waits for something that should happen. A check
// that expects nothing to happen waits on the server's reply instead.
const wait = 5 * time.Second

func main() {
	url := flag.String("url", "tls://127.0.0.1:4222", "NATS server URL")
	ca := flag.String("ca", "", "PEM file of the CA that signed the server certificate")
	cert := flag.String("cert", "", "client certificate of the DDTE components")
	key := flag.String("key", "", "private key of -cert")
	gcert := flag.String("gobmp-cert", "", "client certificate of goBMP")
	gkey := flag.String("gobmp-key", "", "private key of -gobmp-cert")
	subject := flag.String("stream-subject", "", "a subject the goBMP stream must list, because goBMP added it")
	check := flag.String("check", "", "no-certificate or gobmp")
	flag.Parse()

	var err error
	switch *check {
	case "no-certificate":
		err = noCertificate(natsconn.Settings{URL: *url, CA: *ca})
	case "gobmp":
		err = gobmp(
			natsconn.Settings{URL: *url, CA: *ca, Cert: *cert, Key: *key},
			natsconn.Settings{URL: *url, CA: *ca, Cert: *gcert, Key: *gkey}, *subject)
	default:
		fmt.Fprintln(os.Stderr, "usage: natscheck -check no-certificate|gobmp (see the package comment)")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}

// connect opens a connection and returns the permission errors the server
// reports on it.
func connect(s natsconn.Settings, name string) (*nats.Conn, <-chan error, error) {
	tlsCfg, err := s.TLSConfig()
	if err != nil {
		return nil, nil, err
	}
	denied := make(chan error, 16)
	nc, err := nats.Connect(s.URL, nats.Name(name), nats.Secure(tlsCfg), nats.Timeout(wait),
		nats.MaxReconnects(0),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			if strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
				select {
				case denied <- err:
				default:
				}
			}
		}))
	if err != nil {
		return nil, nil, err
	}
	return nc, denied, nil
}

func noCertificate(s natsconn.Settings) error {
	nc, _, err := connect(s, "natscheck-no-certificate")
	if err == nil {
		nc.Close()
		return errors.New("a client without a certificate connected")
	}
	fmt.Println("ok: a client without a certificate is refused:", err)
	return nil
}

func gobmp(listener, g natsconn.Settings, wantSubject string) error {
	lc, _, err := connect(listener, "natscheck-listener")
	if err != nil {
		return fmt.Errorf("the DDTE certificate could not connect: %w", err)
	}
	defer lc.Close()
	gc, denied, err := connect(g, "natscheck-gobmp")
	if err != nil {
		return fmt.Errorf("the goBMP certificate could not connect: %w", err)
	}
	defer gc.Close()

	// Allowed: publish under gobmp.> and see it arrive.
	got := make(chan struct{}, 1)
	sub, err := lc.Subscribe("gobmp.permcheck", func(*nats.Msg) { got <- struct{}{} })
	if err != nil {
		return err
	}
	defer func() { _ = sub.Unsubscribe() }()
	if err := lc.Flush(); err != nil {
		return err
	}
	if err := gc.Publish("gobmp.permcheck", []byte("x")); err != nil {
		return err
	}
	select {
	case <-got:
		fmt.Println("ok: goBMP may publish under gobmp.>")
	case err := <-denied:
		return fmt.Errorf("goBMP was refused a publish under gobmp.>: %w", err)
	case <-time.After(wait):
		return errors.New("a publish by goBMP under gobmp.> never arrived")
	}

	// Allowed: read the goBMP stream, the call it makes to add its subjects.
	js, err := gc.JetStream()
	if err != nil {
		return err
	}
	info, err := js.StreamInfo("goBMP")
	if err != nil {
		return fmt.Errorf("goBMP could not read the goBMP stream: %w", err)
	}
	fmt.Println("ok: goBMP may read the goBMP stream")
	if wantSubject != "" {
		if !slices.Contains(info.Config.Subjects, wantSubject) {
			return fmt.Errorf("the goBMP stream lists %v, not %s", info.Config.Subjects, wantSubject)
		}
		fmt.Println("ok: goBMP added its subject to the stream:", wantSubject)
	}

	// Refused: everything else. Each publish or subscription is answered with
	// the server's permission error.
	refused := []struct {
		what string
		do   func() error
	}{
		{"publish outside gobmp.>", func() error { return gc.Publish("ddte.permcheck", []byte("x")) }},
		{"delete the goBMP stream", func() error { return gc.Publish("$JS.API.STREAM.DELETE.goBMP", nil) }},
		{"read another stream", func() error { return gc.Publish("$JS.API.STREAM.INFO.other", nil) }},
		{"list the account's streams", func() error { return gc.Publish("$JS.API.STREAM.LIST", nil) }},
		{"subscribe to everything", func() error { _, err := gc.SubscribeSync(">"); return err }},
		{"subscribe to gobmp.>", func() error { _, err := gc.SubscribeSync("gobmp.>"); return err }},
	}
	for _, r := range refused {
		if err := r.do(); err != nil {
			return fmt.Errorf("%s: %w", r.what, err)
		}
		select {
		case perr := <-denied:
			fmt.Printf("ok: goBMP is refused: %s (%v)\n", r.what, perr)
		case <-time.After(wait):
			return fmt.Errorf("goBMP was not refused: %s", r.what)
		}
	}
	return nil
}
