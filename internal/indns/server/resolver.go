// Copyright 2015 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package server

import (
	"errors"
	"fmt"
	"io/ioutil"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"

	"github.com/sysinner/innerstack/v2/internal/indns/config"
)

type Resolver struct {
	mu          sync.RWMutex
	servers     map[string]bool
	nameservers []string
	caches      map[string]*ResolverRecordEntry
	hit         uint64
	mis         uint64
	err         uint64
}

type ResolverRecordEntry struct {
	msg *dns.Msg
	ttl uint32
}

var (
	resolvFiles = []string{
		"/etc/resolv.conf",
	}
)

func NewResolver() *Resolver {
	//
	r := &Resolver{
		servers: map[string]bool{},
		caches:  map[string]*ResolverRecordEntry{},
	}
	//
	for _, v := range config.Config.Server.NameServers {
		if err := r.addServer(v); err != nil {
			slog.Warn("add nameserver failed", "error", err)
		}
	}
	//
	for _, v := range resolvFiles {
		if err := r.parseFile(v); err != nil {
			slog.Info("parse resolv file", "error", err)
		}
	}
	//
	return r
}

const maxResolverCacheEntries = 10000

func isSelfDNSAddr(ip net.IP, port int) bool {
	bind := strings.TrimSpace(config.Config.Server.Bind)
	if bind == "" {
		bind = "127.0.0.1:53"
	}
	bHost, bPortStr, err := net.SplitHostPort(bind)
	if err != nil {
		return ip.IsLoopback() && port == 53
	}
	bPort, err := strconv.Atoi(bPortStr)
	if err != nil || bPort != port {
		return false
	}
	if bHost == "" || bHost == "0.0.0.0" || bHost == "::" {
		return ip.IsLoopback()
	}
	if bIP := net.ParseIP(bHost); bIP != nil && bIP.Equal(ip) {
		return true
	}
	return ip.IsLoopback() && port == bPort
}

func (it *Resolver) addServer(nameserver string) error {

	var (
		port = 53
		ipp  = strings.Split(nameserver, ":")
	)

	if len(ipp) == 2 {
		if v, e := strconv.Atoi(ipp[1]); e == nil && v > 0 && v < 65536 {
			port = v
		}
	}

	ip := net.ParseIP(ipp[0])
	if ip == nil {
		return fmt.Errorf("invalid address %s", nameserver)
	}

	// Refuse self/loopback upstream matching our own listener port to prevent
	// infinite self-forwarding storms.
	if isSelfDNSAddr(ip, port) {
		slog.Warn("skipping self nameserver to prevent recursion loop", "addr", nameserver)
		return nil
	}

	addr := fmt.Sprintf("%s:%d", ip.String(), port)

	if _, ok := it.servers[addr]; !ok {
		it.servers[addr] = true
		it.nameservers = append(it.nameservers, addr)
		slog.Info("nameserver added", "addr", addr)
	}

	return nil
}

func (it *Resolver) parseFile(path string) error {

	it.mu.Lock()
	defer it.mu.Unlock()

	bs, err := readFile(path)
	if err != nil {
		return err
	}

	lines := strings.Split(string(bs), "\n")

	for _, line := range lines {

		line = strings.Replace(strings.TrimSpace(line), "\t", " ", -1)

		if !strings.HasPrefix(line, "nameserver") {
			continue
		}

		ar := strings.Split(line, " ")
		if len(ar) != 2 {
			continue
		}

		if err := it.addServer(ar[1]); err != nil {
			slog.Warn("add nameserver from file failed", "error", err)
		}
	}

	return nil
}

func (it *Resolver) Lookup(network string, req *dns.Msg) (*dns.Msg, error) {

	if len(it.nameservers) < 1 {
		return nil, errors.New("no nameserver found")
	}

	var (
		qName = strings.ToLower(req.Question[0].Name)
		hit   *dns.Msg
		tn    = uint32(time.Now().Unix())
	)

	hits := atomic.LoadUint64(&it.hit)
	miss := atomic.LoadUint64(&it.mis)
	errs := atomic.LoadUint64(&it.err)
	if hits > 0 && ((hits+miss+errs)%10000) == 0 {
		it.mu.RLock()
		nRecs := len(it.caches)
		it.mu.RUnlock()
		slog.Info(
			"resolver stats",
			"records",
			nRecs,
			"hit",
			hits,
			"mis",
			miss,
			"err",
			errs,
		)
	}

	{
		it.mu.RLock()
		if p, ok := it.caches[qName]; ok && p.ttl > tn {
			hit = p.msg
		}
		it.mu.RUnlock()

		if hit != nil {
			msg := hit.Copy()
			msg.Id = req.Id
			atomic.AddUint64(&it.hit, 1)
			return msg, nil
		}
	}

	// Normalize upstream query flags so untrusted RD=0 / CD=1 / non-IN queries
	// cannot poison the shared cache.
	upReq := new(dns.Msg)
	upReq.SetQuestion(qName, dns.TypeA)
	upReq.RecursionDesired = true
	upReq.CheckingDisabled = false

	var (
		c = &dns.Client{
			Net:          network,
			ReadTimeout:  netTimeout,
			WriteTimeout: netTimeout,
		}
		rsq = make(chan *dns.Msg, len(it.nameservers))
	)

	lookupAction := func(nameserver string) {
		msg, _, err := c.Exchange(upReq.Copy(), nameserver)
		if err == nil && msg != nil &&
			(msg.Rcode == dns.RcodeSuccess || msg.Rcode == dns.RcodeNameError) {
			rsq <- msg
		}
	}

	for _, v := range it.nameservers {

		go lookupAction(v)

		select {
		case hit = <-rsq:

		case <-time.After(500 * time.Millisecond):
		}

		if hit != nil {
			break
		}
	}

	if hit == nil {
		select {
		case hit = <-rsq:

		case <-time.After(netTimeout):
		}

		if hit == nil {
			atomic.AddUint64(&it.err, 1)
			return nil, errors.New("timeout")
		}
	}

	// Cache only non-empty positive answers with bounded TTL and cache size.
	if hit.Rcode == dns.RcodeSuccess && len(hit.Answer) > 0 {
		ttl := uint32(86400)
		foundTTL := false
		for _, v := range hit.Answer {
			if v != nil && v.Header().Ttl > 0 {
				if !foundTTL || v.Header().Ttl < ttl {
					ttl = v.Header().Ttl
					foundTTL = true
				}
			}
		}
		if !foundTTL || ttl < 10 {
			ttl = 10
		} else if ttl > 86400 {
			ttl = 86400
		}
		nowSec := uint32(time.Now().Unix())
		expireAt := nowSec + ttl

		it.mu.Lock()
		if len(it.caches) >= maxResolverCacheEntries {
			for k, v := range it.caches {
				if v.ttl <= nowSec {
					delete(it.caches, k)
				}
			}
			// If still full after pruning expired entries, evict a small batch.
			evicted := 0
			for k := range it.caches {
				if len(it.caches) < maxResolverCacheEntries || evicted >= 100 {
					break
				}
				delete(it.caches, k)
				evicted++
			}
		}
		it.caches[qName] = &ResolverRecordEntry{
			msg: hit.Copy(),
			ttl: expireAt,
		}
		it.mu.Unlock()
	}

	atomic.AddUint64(&it.mis, 1)

	resp := hit.Copy()
	resp.Id = req.Id
	return resp, nil
}

func readFile(file string) ([]byte, error) {

	fp, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer fp.Close()

	return ioutil.ReadAll(fp)
}
