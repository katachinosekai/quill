package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const localMigrationCommand = "migrate-local"

type localMigrationReply struct {
	Status string `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

func parseLocalMigrationTarget(target string) (string, bool) {
	id, ok := strings.CutPrefix(target, "id:")
	return id, ok && sessionIDRe.MatchString(id)
}

func localMigrationCLI(sock string, args []string, out, errOut io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(errOut, "usage: quill migrate-local id:SESSION_ID")
		return 2
	}
	if _, ok := parseLocalMigrationTarget(args[0]); !ok {
		fmt.Fprintln(errOut, "usage: quill migrate-local id:SESSION_ID")
		return 2
	}
	lines, ok := commandReply(sock, localMigrationCommand+" "+args[0])
	var reply localMigrationReply
	switch {
	case !ok || len(lines) == 0:
		fmt.Fprintln(errOut, "no running Quill Desktop answered")
	case len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &reply) != nil || reply.Status == "" && reply.Error == "":
		fmt.Fprintln(errOut, "invalid Direct local migration receipt")
	case reply.Error != "":
		fmt.Fprintln(errOut, reply.Error)
	default:
		fmt.Fprintln(out, reply.Status)
		return 0
	}
	return 1
}

func (d *desk) localMigrationSocket(target string, conn net.Conn) localMigrationReply {
	id, ok := parseLocalMigrationTarget(target)
	if !ok {
		return localMigrationReply{Error: "invalid Direct local migration target"}
	}
	chain := peerChain(conn)
	if len(chain) == 0 {
		return localMigrationReply{Error: "Direct local migration requires an authenticated local connection"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out := make(chan localMigrationReply, 1)
	d.do(func() {
		if ctx.Err() != nil {
			return
		}
		if !d.localMigrationPeerAllowed(chain) {
			out <- localMigrationReply{Error: "Direct local migration is available to the owner or the Quill operator"}
			return
		}
		out <- d.requestLocalMigrationReview(id)
	})
	select {
	case reply := <-out:
		return reply
	case <-ctx.Done():
		return localMigrationReply{Error: "Direct local migration receipt timed out"}
	}
}

func (d *desk) localMigrationPeerAllowed(chain []int) bool {
	for _, pid := range chain {
		for _, s := range d.sessions {
			if s != nil && s.proc != nil && s.proc.PID() == pid {
				_, owned := d.ownPIDs.Load(pid)
				return owned && s.running() && operatorWindowRole(hiddenRole(s)) == roleQuill
			}
		}
		if _, owned := d.ownPIDs.Load(pid); owned {
			return false
		}
	}
	return len(chain) != 0
}

func (d *desk) requestLocalMigrationReview(id string) localMigrationReply {
	s := d.sessions[id]
	m, err := d.legacyLocalMigrationTarget(s)
	if err != nil {
		return localMigrationReply{Error: err.Error()}
	}
	if s.localMigration != nil {
		return localMigrationReply{Status: "Direct local migration review is already open or pending."}
	}
	if d.win == nil || d.win.Canvas().Overlays().Top() != nil {
		return localMigrationReply{Error: "close the open Desktop dialog or menu before reviewing a migration"}
	}
	d.showWindow()
	d.open(id)
	d.openLegacyLocalMigrationReview(s, m)
	return localMigrationReply{Status: "Direct local migration review requested in Quill Desktop."}
}
