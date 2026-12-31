package updatecmd

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/stale"
	"github.com/inode64/glus/pkgdb"
)

const (
	// The fields of a line of /proc/net/tcp and its kin.
	socketLocalField = 1
	socketStateField = 3
	socketInodeField = 9
	// tcpListen is the state of a TCP socket that waits for connections, and udpUnconnected that of a UDP socket
	// that takes datagrams from anyone.
	tcpListen      = "0A"
	udpUnconnected = "07"
	socketPrefix   = "socket:["
	// commLimit bounds the name of a process, which the kernel keeps to 16 bytes.
	commLimit   = 4096
	protocolTCP = "tcp"
	protocolUDP = "udp"
	// kernelInode is the inode of a socket that the kernel holds, which no open file holds.
	kernelInode = "0"
	// An address of /proc/net is in hexadecimal, in words of 32 bits, and its port has 16 bits.
	hexBase     = 16
	addressWord = 4
	portBits    = 16
	// The sizes of IPv4 and IPv6 addresses.
	net4Size = 4
	net6Size = 16
)

// socketTable is a table of /proc/net and the state of the sockets of it that wait.
type socketTable struct {
	name, protocol, state string
}

func socketTables() []socketTable {
	return []socketTable{
		{name: protocolTCP, protocol: protocolTCP, state: tcpListen},
		{name: protocolTCP + "6", protocol: protocolTCP, state: tcpListen},
		{name: protocolUDP, protocol: protocolUDP, state: udpUnconnected},
		{name: protocolUDP + "6", protocol: protocolUDP, state: udpUnconnected},
	}
}

// socket is a socket that waits, and the programs of the processes that hold it.
type socket struct {
	address  netip.AddrPort
	protocol string
	inode    string
	programs []string
	// alien tells that a program of no package holds it.
	alien bool
}

// process is what glus audit tells of a process that holds a socket.
type process struct {
	words string
	// alien tells that its program is in the mount namespace of the system, and no package installed it.
	alien bool
	// unknown tells that the executable or package ownership of the process could not be established.
	unknown bool
}

// listening tells the sockets that wait for connections, over TCP, or for datagrams, over UDP, with the programs that
// hold them and their packages. A program that no package installed needs attention: what waits on the network
// should come from a package. The programs of containers, in other mount namespaces, are named as they are.
func (a *audit) listening(ctx context.Context) finding {
	const name = "listening"

	sockets, err := a.readSockets()
	if err != nil {
		return unknown(name, err)
	}

	if len(sockets) == 0 {
		return found(name, stateOK, "no socket waits for connections", "", nil)
	}

	holders := a.socketHolders(ctx, sockets)

	var aliens, unknownHolders int

	for index := range sockets {
		item := &sockets[index]

		var unresolved bool

		item.programs, item.alien, unresolved = holders.of(item.inode)

		switch {
		case item.inode == kernelInode:
			item.programs = []string{"the kernel"}
		case len(item.programs) == 0:
			unknownHolders++
			item.programs = []string{"no process found"}
		case unresolved:
			unknownHolders++
		}

		if item.alien {
			aliens++
		}
	}

	// Those of programs of no package first.
	slices.SortStableFunc(sockets, func(one, other socket) int {
		return cmp.Compare(boolRank(!one.alien), boolRank(!other.alien))
	})

	summary := cli.Plural(len(sockets), "socket waits", "sockets wait")
	items := socketLines(sockets)

	switch {
	case aliens > 0:
		return found(name, stateAttention, summary+"; "+strconv.Itoa(aliens)+" held by a program that no package "+
			"installed", "find what started them", items)
	// Without root, or with /proc mounted hidepid, the processes of others are not read, or not even listed.
	case unknownHolders > 0:
		return found(name, stateUnknown, summary+"; "+cli.Plural(unknownHolders, "has", "have")+
			" no process that could be read", asRoot, items)
	default:
		return found(name, stateOK, summary+", each held by a program of a package or by the kernel", "", items)
	}
}

// socketLines are the lines of the sockets, in order. The sockets of the same address and programs, as each thread
// of a server that uses SO_REUSEPORT opens, are one line, with their number.
func socketLines(sockets []socket) []string {
	var lines []string

	counts := map[string]int{}

	for index := range sockets {
		words := sockets[index].words()
		if counts[words] == 0 {
			lines = append(lines, words)
		}

		counts[words]++
	}

	for index, words := range lines {
		if counts[words] > 1 {
			lines[index] = words + " (" + strconv.Itoa(counts[words]) + " sockets)"
		}
	}

	return lines
}

// words tell the socket and what holds it.
func (s *socket) words() string {
	return s.protocol + " " + s.address.String() + ": " + strings.Join(s.programs, "; ")
}

// readSockets are the sockets that wait, from the tables of /proc/net of the running system, sorted by protocol,
// port and address. A table that does not exist, as without IPv6, has none.
func (a *audit) readSockets() ([]socket, error) {
	var sockets []socket

	for _, table := range socketTables() {
		content, err := os.ReadFile(a.sys.proc("net", table.name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("read the sockets: %w", err)
		}

		for _, line := range contentLines(string(content))[1:] {
			fields := strings.Fields(line)
			if len(fields) <= socketInodeField || fields[socketStateField] != table.state {
				continue
			}

			address, ok := socketAddress(fields[socketLocalField])
			if ok {
				sockets = append(sockets, socket{
					address: address, protocol: table.protocol, inode: fields[socketInodeField], programs: nil,
					alien: false,
				})
			}
		}
	}

	slices.SortFunc(sockets, func(one, other socket) int {
		return cmp.Or(strings.Compare(one.protocol, other.protocol),
			cmp.Compare(one.address.Port(), other.address.Port()), one.address.Addr().Compare(other.address.Addr()))
	})

	return sockets, nil
}

// socketAddress reads an address of /proc/net, such as 0100007F:0035: the address in hexadecimal, in words of 32
// bits in the order of the host, then the port.
func socketAddress(field string) (netip.AddrPort, bool) {
	host, portText, found := strings.Cut(field, ":")
	if !found {
		return netip.AddrPort{}, false
	}

	raw, err := hex.DecodeString(host)
	if err != nil || (len(raw) != net4Size && len(raw) != net6Size) {
		return netip.AddrPort{}, false
	}

	port, err := strconv.ParseUint(portText, hexBase, portBits)
	if err != nil {
		return netip.AddrPort{}, false
	}

	// Each word as the host stores it, to the order of the network.
	for offset := 0; offset < len(raw); offset += addressWord {
		binary.BigEndian.PutUint32(raw[offset:], binary.NativeEndian.Uint32(raw[offset:]))
	}

	address, _ := netip.AddrFromSlice(raw)

	return netip.AddrPortFrom(address.Unmap(), uint16(port)), true
}

// socketOwners are the processes that hold each socket, by its inode.
type socketOwners map[string][]process

// of are the words of the processes that hold the socket inode, each program once, whether one of them is a
// program that no package installed, and whether any holder could not be verified.
func (o socketOwners) of(inode string) ([]string, bool, bool) {
	var (
		words   []string
		alien   bool
		unknown bool
	)

	for _, holder := range o[inode] {
		if !slices.Contains(words, holder.words) {
			words = append(words, holder.words)
		}

		alien = alien || holder.alien
		unknown = unknown || holder.unknown
	}

	return words, alien, unknown
}

// socketHolders finds the processes that hold sockets, through the links of their open files. Those that cannot be
// read, as those of others without root, hold none.
func (a *audit) socketHolders(ctx context.Context, sockets []socket) socketOwners {
	wanted := map[string]bool{}
	for _, item := range sockets {
		wanted[item.inode] = true
	}

	proc := a.sys.proc()
	owners := socketOwners{}

	pids, err := stale.PIDs(proc)
	if err != nil {
		return owners
	}

	ownRoot, err := os.Stat(a.sys.root)
	if err != nil {
		// Without it, no process has a root of its own.
		ownRoot = nil
	}

	for _, pid := range pids {
		if ctx.Err() != nil {
			break
		}

		name := strconv.Itoa(pid)
		dir := filepath.Join(proc, name)

		inodes, err := heldSockets(dir, wanted)
		if err != nil || len(inodes) == 0 {
			continue
		}

		holder := a.describeProcess(ctx, dir, name, ownRoot)
		for _, inode := range inodes {
			owners[inode] = append(owners[inode], holder)
		}
	}

	return owners
}

// heldSockets are the sockets among wanted that the process of dir holds open.
func heldSockets(dir string, wanted map[string]bool) ([]string, error) {
	files, err := os.ReadDir(filepath.Join(dir, "fd"))
	if err != nil {
		return nil, fmt.Errorf("read the open files: %w", err)
	}

	var inodes []string

	for _, file := range files {
		target, err := os.Readlink(filepath.Join(dir, "fd", file.Name()))
		if err != nil {
			continue
		}

		inode, isSocket := strings.CutPrefix(target, socketPrefix)
		inode = strings.TrimSuffix(inode, "]")

		if isSocket && wanted[inode] && !slices.Contains(inodes, inode) {
			inodes = append(inodes, inode)
		}
	}

	return inodes, nil
}

// describeProcess tells the program of the process pid, whose directory of /proc is dir, and its package. A process
// whose root directory is not ownRoot, that of the system, runs in a container or a chroot: its program is a path
// of that root, which the packages of the system do not tell. A service that systemd sandboxes in a mount namespace
// of its own keeps the root of the system.
func (a *audit) describeProcess(ctx context.Context, dir, pid string, ownRoot fs.FileInfo) process {
	comm, err := a.root.ReadFileLimit(path.Join(procDir, pid, "comm"), commLimit)
	if err != nil {
		comm = nil
	}

	words := cmp.Or(strings.TrimSpace(string(comm)), "pid "+pid)

	program, err := os.Readlink(filepath.Join(dir, "exe"))
	if err != nil {
		return process{words: words + " (pid " + pid + ")", alien: false, unknown: true}
	}

	program, deleted := strings.CutSuffix(program, stale.Deleted)

	root, err := os.Stat(filepath.Join(dir, "root"))
	if err == nil && ownRoot != nil && !os.SameFile(root, ownRoot) {
		return process{words: words + ": " + program + " in a container", alien: false, unknown: false}
	}

	index, err := a.packageIndex(ctx)
	if err != nil {
		return process{words: words + ": " + program, alien: false, unknown: true}
	}

	owner, recorded := index.Lookup(pkgdb.Canonical(a.root, program))

	switch {
	// An update that replaces a program leaves its path to a package: one that has none was only deleted, as a
	// program that hides itself does.
	case deleted && (!recorded || owner.Flags&pkgdb.FlagObj == 0):
		return process{
			words: words + ": " + program + ", of no package and deleted since it started", alien: true, unknown: false,
		}
	case !recorded || owner.Flags&pkgdb.FlagObj == 0:
		return process{words: words + ": " + program + ", of no package", alien: true, unknown: false}
	case deleted:
		return process{words: words + ": " + program + ", replaced since it started", alien: false, unknown: false}
	case owner.Package == pkgdb.SeveralPackages:
		return process{words: words + ": " + program, alien: false, unknown: false}
	default:
		return process{
			words:   words + ": " + program + " of " + index.Packages()[owner.Package].String(),
			alien:   false,
			unknown: false,
		}
	}
}
