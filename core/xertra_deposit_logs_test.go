// Copyright 2026 The go-stratis Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
)

// TestXertraDepositLogs (test case R-04) runs every DepositEvent log ever emitted by the deposit contract
// 0x...1001 on Auroria and mainnet through the EIP-6110 parser (ParseDepositLogs), offline. The logs are
// the raw eth_getLogs responses kept in the folder named by XERTRA_DEPOSITS_DIR (subfolders auroria and
// mainnet, files logs-*.json); the test is skipped without it.
//
// Besides "the parser accepts it", each log is checked against its ABI layout (offsets and lengths), the
// parsed request against the log fields, and the deposit indices for being 0, 1, 2, ... without gaps. It
// also logs the deposit tree root (hash_tree_root of List[DepositData, 2**32]) of all deposits.
func TestXertraDepositLogs(t *testing.T) {
	dir := os.Getenv("XERTRA_DEPOSITS_DIR")
	if dir == "" {
		t.Skip("XERTRA_DEPOSITS_DIR not set")
	}
	for _, tc := range []struct {
		name string
		cfg  *params.ChainConfig
	}{
		{"auroria", params.AuroriaChainConfig},
		{"mainnet", params.MainnetChainConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.cfg.DepositContractAddress != common.HexToAddress("0x1001") {
				t.Fatalf("deposit contract address %v", tc.cfg.DepositContractAddress)
			}
			logs := readDepositLogs(t, filepath.Join(dir, tc.name))
			if len(logs) == 0 {
				t.Fatal("no logs found")
			}
			// Parse block by block, as the state processor does.
			var (
				requests [][]byte
				failures int
			)
			for start := 0; start < len(logs); {
				end := start
				for end < len(logs) && logs[end].BlockNumber == logs[start].BlockNumber {
					end++
				}
				var reqs [][]byte
				if err := ParseDepositLogs(&reqs, logs[start:end], tc.cfg); err != nil {
					failures++
					t.Errorf("block %d: %v", logs[start].BlockNumber, err)
				} else if len(reqs) != 1 || reqs[0][0] != 0 || (len(reqs[0])-1) != 192*(end-start) {
					failures++
					t.Errorf("block %d: %d logs gave %d request lists", logs[start].BlockNumber, end-start, len(reqs))
				} else {
					for i := 0; i < end-start; i++ {
						requests = append(requests, reqs[0][1+192*i:1+192*(i+1)])
					}
				}
				start = end
			}
			if failures > 0 {
				t.Fatalf("%d of %d logs, %d blocks failed to parse", len(logs)-len(requests), len(logs), failures)
			}
			var (
				tree     depositTree
				total    uint64
				firstBlk = logs[0].BlockNumber
				lastBlk  = logs[len(logs)-1].BlockNumber
			)
			for i, req := range requests {
				checkDepositLog(t, i, logs[i], req)
				amount := binary.LittleEndian.Uint64(req[80:88])
				total += amount
				tree.add(depositDataRoot(req[0:48], req[48:80], amount, req[88:184]))
			}
			t.Logf("%s: %d logs in blocks %d..%d parsed, 0 failures, indices 0..%d, total %d gwei, deposit root %x",
				tc.name, len(logs), firstBlk, lastBlk, len(logs)-1, total, tree.root())
		})
	}
}

func readDepositLogs(t *testing.T, dir string) []*types.Log {
	files, err := filepath.Glob(filepath.Join(dir, "logs-*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var logs []*types.Log
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var resp struct {
			Result []*types.Log `json:"result"`
			Error  any          `json:"error"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if resp.Error != nil {
			t.Fatalf("%s: RPC error %v", f, resp.Error)
		}
		for _, l := range resp.Result {
			if l.Removed {
				t.Fatalf("%s: removed log in block %d", f, l.BlockNumber)
			}
		}
		logs = append(logs, resp.Result...)
	}
	slices.SortFunc(logs, func(a, b *types.Log) int {
		if a.BlockNumber != b.BlockNumber {
			return int(a.BlockNumber) - int(b.BlockNumber)
		}
		return int(a.Index) - int(b.Index)
	})
	return logs
}

// checkDepositLog checks the ABI layout of DepositEvent(bytes pubkey, bytes withdrawal_credentials,
// bytes amount, bytes signature, bytes index) and that the parsed request carries the same values.
func checkDepositLog(t *testing.T, i int, l *types.Log, req []byte) {
	t.Helper()
	d := l.Data
	word := func(off int) uint64 { return binary.BigEndian.Uint64(d[off+24 : off+32]) }
	wantOffsets := []uint64{0xa0, 0x100, 0x140, 0x180, 0x200}
	wantLens := []uint64{48, 32, 8, 96, 8}
	var fields [5][]byte
	for k := range 5 {
		if got := word(32 * k); got != wantOffsets[k] {
			t.Fatalf("deposit %d (block %d): field %d offset %#x, want %#x", i, l.BlockNumber, k, got, wantOffsets[k])
		}
		if got := word(int(wantOffsets[k])); got != wantLens[k] {
			t.Fatalf("deposit %d (block %d): field %d length %d, want %d", i, l.BlockNumber, k, got, wantLens[k])
		}
		start := int(wantOffsets[k]) + 32
		fields[k] = d[start : start+int(wantLens[k])]
	}
	if !bytes.Equal(req[0:48], fields[0]) || !bytes.Equal(req[48:80], fields[1]) || !bytes.Equal(req[80:88], fields[2]) ||
		!bytes.Equal(req[88:184], fields[3]) || !bytes.Equal(req[184:192], fields[4]) {
		t.Fatalf("deposit %d (block %d): request does not match the log fields", i, l.BlockNumber)
	}
	if idx := binary.LittleEndian.Uint64(fields[4]); idx != uint64(i) {
		t.Fatalf("deposit %d (block %d): index %d, want %d", i, l.BlockNumber, idx, i)
	}
}

func sha(a, b []byte) []byte {
	h := sha256.New()
	h.Write(a)
	h.Write(b)
	return h.Sum(nil)
}

// depositDataRoot is hash_tree_root(DepositData{pubkey, withdrawal_credentials, amount, signature}).
func depositDataRoot(pubkey, wc []byte, amount uint64, sig []byte) []byte {
	pad := func(b []byte, n int) []byte { return append(slices.Clone(b), make([]byte, n-len(b))...) }
	pk := pad(pubkey, 64)
	pkRoot := sha(pk[:32], pk[32:])
	s := pad(sig, 128)
	sigRoot := sha(sha(s[:32], s[32:64]), sha(s[64:96], s[96:]))
	amt := make([]byte, 32)
	binary.LittleEndian.PutUint64(amt, amount)
	return sha(sha(pkRoot, wc), sha(amt, sigRoot))
}

// depositTree is the deposit contract's incremental Merkle tree (depth 32) with the count mixed in.
type depositTree struct {
	branch [32][]byte
	count  uint64
}

func (d *depositTree) add(leaf []byte) {
	d.count++
	size, node := d.count, leaf
	for h := 0; h < 32; h++ {
		if size&1 == 1 {
			d.branch[h] = node
			return
		}
		node = sha(d.branch[h], node)
		size >>= 1
	}
}

func (d *depositTree) root() []byte {
	zero := make([]byte, 32)
	node, size := make([]byte, 32), d.count
	for h := 0; h < 32; h++ {
		if size&1 == 1 {
			node = sha(d.branch[h], node)
		} else {
			node = sha(node, zero)
		}
		zero = sha(zero, zero)
		size >>= 1
	}
	cnt := make([]byte, 32)
	binary.LittleEndian.PutUint64(cnt, d.count)
	return sha(node, cnt)
}
