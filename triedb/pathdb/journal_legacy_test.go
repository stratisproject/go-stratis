// Copyright 2026 The go-ethereum Authors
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

package pathdb

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
)

func init() {
	if os.Getenv("PATHDB_TEST_LOG") != "" {
		log.SetDefault(log.NewLogger(log.NewTerminalHandlerWithLevel(os.Stderr, log.LevelDebug, false)))
	}
}

// legacyNodes converts a node set into the v1 journal representation.
func legacyNodes(s *nodeSet) []legacyJournalNodes {
	var out []legacyJournalNodes
	if len(s.accountNodes) > 0 {
		entry := legacyJournalNodes{Owner: common.Hash{}}
		for path, n := range s.accountNodes {
			entry.Nodes = append(entry.Nodes, legacyJournalNode{Path: []byte(path), Blob: n.Blob})
		}
		out = append(out, entry)
	}
	for owner, subset := range s.storageNodes {
		entry := legacyJournalNodes{Owner: owner}
		for path, n := range subset {
			entry.Nodes = append(entry.Nodes, legacyJournalNode{Path: []byte(path), Blob: n.Blob})
		}
		out = append(out, entry)
	}
	return out
}

// encodeLegacyJournal encodes the layer tree below (and including) head in the
// format geth v1.14 writes at shutdown (journal version 1, see
// triedb/pathdb/journal.go at v1.14.7). The storage keys of the original
// values are slot hashes there, as in a v0 state history.
func encodeLegacyJournal(t *testing.T, db *Database, head common.Hash, diskRoot common.Hash) []byte {
	t.Helper()

	var layers []layer
	for cur := db.tree.get(head); ; {
		layers = append(layers, cur)
		dl, ok := cur.(*diffLayer)
		if !ok {
			break
		}
		cur = dl.parentLayer()
	}
	slices.Reverse(layers)
	disk := layers[0].(*diskLayer)

	w := new(bytes.Buffer)
	enc := func(v interface{}) {
		if err := rlp.Encode(w, v); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}
	enc(legacyJournalVersion)
	enc(diskRoot)
	enc(disk.root)
	enc(disk.id)
	enc(legacyNodes(disk.buffer.nodes))
	for _, l := range layers[1:] {
		dl := l.(*diffLayer)
		enc(dl.root)
		enc(dl.block)
		enc(legacyNodes(dl.nodes.nodeSet))

		var accounts legacyJournalAccounts
		for addr, blob := range dl.states.accountOrigin {
			accounts.Addresses = append(accounts.Addresses, addr)
			accounts.Accounts = append(accounts.Accounts, blob)
		}
		enc(accounts)

		storages := make([]legacyJournalStorage, 0, len(dl.states.storageOrigin))
		for addr, slots := range dl.states.storageOrigin {
			entry := legacyJournalStorage{Account: addr}
			for key, val := range slots {
				hash := key
				if dl.states.rawStorageKey {
					hash = crypto.Keccak256Hash(key.Bytes())
				}
				entry.Hashes = append(entry.Hashes, hash)
				entry.Slots = append(entry.Slots, val)
			}
			storages = append(storages, entry)
		}
		enc(storages)
	}
	return w.Bytes()
}

// persistedRoot returns the root of the state in the key-value store.
func persistedRoot(t *testing.T, db *Database) common.Hash {
	t.Helper()
	root, err := db.hasher(rawdb.ReadAccountTrieNode(db.diskdb, nil))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// newLegacyTester builds a database with a disk layer, possibly holding
// buffered transitions, and maxDiffLayers diff layers on top, then closes it
// with a v1 journal in place of the current one.
func newLegacyTester(t *testing.T, layers int, writeBuffer int, corrupt func(blob []byte) []byte) (*tester, common.Hash) {
	t.Helper()

	tester := newTester(t, &testerConfig{layers: layers, writeBuffer: &writeBuffer})
	bottom := tester.db.tree.bottom()
	if bottom.buffer.layers == 0 && writeBuffer > 1024*1024 {
		t.Fatal("expected buffered transitions in the disk layer")
	}
	diskRoot := persistedRoot(t, tester.db)
	blob := encodeLegacyJournal(t, tester.db, tester.lastHash(), diskRoot)
	if corrupt != nil {
		blob = corrupt(blob)
	}
	tester.db.Close()
	rawdb.WriteTrieJournal(tester.db.diskdb, blob)
	return tester, diskRoot
}

func TestLegacyJournalMigration(t *testing.T) {
	// Big buffer: nothing flushed, every transition below the diff layers is
	// in the disk-layer buffer (the usual v1.14 shutdown state).
	t.Run("buffered", func(t *testing.T) { testLegacyJournalMigration(t, 64*1024*1024) })
	// Small buffer: some transitions already flushed, some still buffered.
	t.Run("partly-flushed", func(t *testing.T) { testLegacyJournalMigration(t, 256*1024) })
}

func testLegacyJournalMigration(t *testing.T, writeBuffer int) {
	maxDiffLayers = 4
	defer func() {
		maxDiffLayers = 128
	}()
	tester, diskRoot := newLegacyTester(t, 16, writeBuffer, nil)
	defer tester.release()

	stored := rawdb.ReadPersistentStateID(tester.db.diskdb)
	tester.db = New(tester.db.diskdb, legacyConfig(tester), false)

	// The persistent state is the head state, nothing is left in memory.
	if tester.db.tree.len() != 1 {
		t.Fatalf("layers: have %d, want 1", tester.db.tree.len())
	}
	bottom := tester.db.tree.bottom()
	if bottom.rootHash() != tester.lastHash() {
		t.Fatalf("disk root: have %x, want %x (persisted before %x)", bottom.rootHash(), tester.lastHash(), diskRoot)
	}
	if bottom.stateID() != uint64(len(tester.roots)) {
		t.Fatalf("state id: have %d, want %d (persisted before %d)", bottom.stateID(), len(tester.roots), stored)
	}
	if id := rawdb.ReadPersistentStateID(tester.db.diskdb); id != uint64(len(tester.roots)) {
		t.Fatalf("persisted state id: have %d, want %d", id, len(tester.roots))
	}
	if len(rawdb.ReadTrieJournal(tester.db.diskdb)) != 0 {
		t.Fatal("legacy journal not removed")
	}
	if err := tester.verifyState(tester.lastHash()); err != nil {
		t.Fatalf("head state: %v", err)
	}
	// One state history per transition, linked root to parent.
	if err := tester.verifyHistory(); err != nil {
		t.Fatalf("state history: %v", err)
	}
	for i, root := range tester.roots {
		if id := rawdb.ReadStateID(tester.db.diskdb, root); id == nil || *id != uint64(i+1) {
			t.Fatalf("state id lookup of layer %d: have %v, want %d", i, id, i+1)
		}
	}
	// The written histories carry the right original values: roll back one
	// transition at a time and check every state on the way down.
	for i := len(tester.roots) - 1; i >= 0; i-- {
		parent := types.EmptyRootHash
		if i > 0 {
			parent = tester.roots[i-1]
		}
		if err := tester.db.Recover(parent); err != nil {
			t.Fatalf("recover to layer %d: %v", i-1, err)
		}
		if i > 0 {
			if err := tester.verifyState(parent); err != nil {
				t.Fatalf("state after recovering to layer %d: %v", i-1, err)
			}
		}
	}
}

// TestLegacyJournalMismatch checks that a v1 journal which does not line up
// with the persisted state is left alone and the upstream behaviour applies.
func TestLegacyJournalMismatch(t *testing.T) {
	maxDiffLayers = 4
	defer func() {
		maxDiffLayers = 128
	}()
	// Wrong persisted root in the header.
	tester, diskRoot := newLegacyTester(t, 16, 64*1024*1024, func(blob []byte) []byte {
		i := bytes.Index(blob, []byte{0xa0}) // first 32-byte string: the disk root
		blob[i+1] ^= 0xff
		return blob
	})
	defer tester.release()

	tester.db = New(tester.db.diskdb, legacyConfig(tester), false)
	if root := tester.db.tree.bottom().rootHash(); root != diskRoot {
		t.Fatalf("disk root: have %x, want the persisted root %x", root, diskRoot)
	}
	if tester.db.tree.len() != 1 {
		t.Fatalf("layers: have %d, want 1", tester.db.tree.len())
	}
	if err := tester.verifyState(tester.lastHash()); err == nil {
		t.Fatal("head state should not be available")
	}
}

// TestLegacyJournalHistoryGap checks that the migration is not attempted when
// the state history does not end at the disk layer.
func TestLegacyJournalHistoryGap(t *testing.T) {
	maxDiffLayers = 4
	defer func() {
		maxDiffLayers = 128
	}()
	tester, diskRoot := newLegacyTester(t, 16, 64*1024*1024, nil)
	defer tester.release()

	ancient, err := tester.db.diskdb.AncientDatadir()
	if err != nil {
		t.Fatal(err)
	}
	freezer, err := rawdb.NewStateFreezer(ancient, false, false)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := freezer.Ancients()
	if _, err := freezer.TruncateHead(head - 1); err != nil {
		t.Fatal(err)
	}
	freezer.Close()

	tester.db = New(tester.db.diskdb, legacyConfig(tester), false)
	if root := tester.db.tree.bottom().rootHash(); root != diskRoot {
		t.Fatalf("disk root: have %x, want the persisted root %x", root, diskRoot)
	}
	if err := tester.verifyState(tester.lastHash()); err == nil {
		t.Fatal("head state should not be available")
	}
}

// legacyConfig returns the tester's configuration with the trienode history
// disabled. That history does not exist in v1.14 and is off by default
// (--history.trienode); with it enabled the empty trienode freezer stops the
// upgraded node with a history gap error, migration or not.
func legacyConfig(tester *tester) *Config {
	cfg := *tester.db.config
	cfg.TrienodeHistory = -1
	return &cfg
}
