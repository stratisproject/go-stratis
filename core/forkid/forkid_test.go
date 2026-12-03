// Copyright 2019 The go-ethereum Authors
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

package forkid

import (
	"bytes"
	"hash/crc32"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rlp"
)

// The fork IDs below are the ones the live Xertra networks advertise: they were
// computed with the geth v1.14.7 based client (go-stratis master, 0373d09dd) and
// must never change for already activated forks, otherwise nodes stop peering.
const (
	// Xertra mainnet (chain 105105): only the StratisMasterNode V2 fork is
	// block-scheduled past genesis, Shanghai/Cancun are active from genesis.
	mainnetForkV2 = 2587200
	mainnetSumGen = 0x7ed413a6 // genesis .. V2
	mainnetSumV2  = 0x0e75372f // V2 ..

	// Auroria testnet (chain 205205): StratisMasterNode V1 and V2 forks.
	auroriaForkV1 = 46700
	auroriaForkV2 = 245700
	auroriaSumGen = 0xaeab4a00 // genesis .. V1
	auroriaSumV1  = 0xcf0e11c9 // V1 .. V2
	auroriaSumV2  = 0x6d3f00f2 // V2 ..
)

// TestCreation tests that different genesis and fork rule combinations result in
// the correct fork ID.
func TestCreation(t *testing.T) {
	type testcase struct {
		head uint64
		time uint64
		want ID
	}
	tests := []struct {
		config  *params.ChainConfig
		genesis *types.Block
		cases   []testcase
	}{
		// Mainnet test cases
		{
			params.MainnetChainConfig,
			core.DefaultGenesisBlock().ToBlock(),
			[]testcase{
				{0, 1710353050, ID{Hash: checksumToBytes(mainnetSumGen), Next: mainnetForkV2}},       // Genesis (Shanghai and Cancun active from genesis)
				{1, 1710353065, ID{Hash: checksumToBytes(mainnetSumGen), Next: mainnetForkV2}},       // First block
				{2587199, 1750000000, ID{Hash: checksumToBytes(mainnetSumGen), Next: mainnetForkV2}}, // Last block before StratisMasterNode V2
				{2587200, 1750000000, ID{Hash: checksumToBytes(mainnetSumV2), Next: 0}},              // First StratisMasterNode V2 block
				{5596000, 1795843800, ID{Hash: checksumToBytes(mainnetSumV2), Next: 0}},              // Recent head
				{50000000, 2000000000, ID{Hash: checksumToBytes(mainnetSumV2), Next: 0}},             // Future block, no further fork scheduled
			},
		},
		// Auroria test cases
		{
			params.AuroriaChainConfig,
			core.DefaultAuroriaGenesisBlock().ToBlock(),
			[]testcase{
				{0, 1741097967, ID{Hash: checksumToBytes(auroriaSumGen), Next: auroriaForkV1}},     // Genesis (Shanghai and Cancun active from genesis)
				{46699, 1742000000, ID{Hash: checksumToBytes(auroriaSumGen), Next: auroriaForkV1}}, // Last block before StratisMasterNode V1
				{46700, 1742000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: auroriaForkV2}},  // First StratisMasterNode V1 block
				{245699, 1745000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: auroriaForkV2}}, // Last block before StratisMasterNode V2
				{245700, 1745000000, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}},             // First StratisMasterNode V2 block
				{2871000, 1795843800, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}},            // Recent head
				{50000000, 2000000000, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}},           // Future block, no further fork scheduled
			},
		},
	}
	for i, tt := range tests {
		for j, ttt := range tt.cases {
			if have := NewID(tt.config, tt.genesis, ttt.head, ttt.time); have != ttt.want {
				t.Errorf("test %d, case %d: fork ID mismatch: have %x, want %x", i, j, have, ttt.want)
			}
		}
	}
}

// TestValidation tests that a local peer correctly validates and accepts a remote
// fork ID.
func TestValidation(t *testing.T) {
	var (
		mainnetGenesis = core.DefaultGenesisBlock().ToBlock()
		auroriaGenesis = core.DefaultAuroriaGenesisBlock().ToBlock()
		mainnet        = params.MainnetChainConfig
		auroria        = params.AuroriaChainConfig
	)
	// Neither Xertra network has a timestamp fork after genesis yet. To keep the
	// timestamp based rules covered, derive a config from Auroria that schedules
	// Prague in the future. Its checksum is derived, not a live network value.
	const (
		pragueTime = 2000000000
		recentTime = 1795843800
	)
	timeConfig := *params.AuroriaChainConfig
	timeConfig.PragueTime = new(uint64)
	*timeConfig.PragueTime = pragueTime
	pragueSum := checksumUpdate(auroriaSumV2, pragueTime)

	tests := []struct {
		config  *params.ChainConfig
		genesis *types.Block
		head    uint64
		time    uint64
		id      ID
		err     error
	}{
		//------------------
		// Block based tests (Auroria: two block forks)
		//------------------

		// Local is on the latest fork, remote announces the same. No future fork is announced.
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}, nil},

		// Local is on the latest fork, remote announces the same and also a future fork at
		// a block that local does not know about yet (but has not passed either).
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: math.MaxUint64}, nil},

		// Local is one block before the V2 fork (and aware of it), remote announces the V1
		// checksum but is not yet aware of V2 (e.g. non updated node before the fork).
		// In this case we do not know if V2 passed yet or not.
		{auroria, auroriaGenesis, 245699, 1745000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: 0}, nil},

		// Local is one block before the V2 fork, remote announces V1 + knowledge about V2.
		// Remote is simply out of sync, accept.
		{auroria, auroriaGenesis, 245699, 1745000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: auroriaForkV2}, nil},

		// Local is one block before the V2 fork, remote announces V1 + knowledge about a
		// fork at an unknown future block. Local is out of sync, accept.
		{auroria, auroriaGenesis, 245699, 1745000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: math.MaxUint64}, nil},

		// Local is at the V2 fork block, remote announces V1 + knowledge about V2. Remote
		// is simply out of sync, accept.
		{auroria, auroriaGenesis, 245700, 1745000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: auroriaForkV2}, nil},

		// Local is far past V2, remote announces V1 + knowledge about V2. Remote is
		// definitely out of sync. It may or may not need the fork, we cannot know, accept.
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV1), Next: auroriaForkV2}, nil},

		// Local is far past V2, remote announces the genesis checksum + knowledge about
		// V1. Remote is definitely out of sync, accept.
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumGen), Next: auroriaForkV1}, nil},

		// Local is before V2, remote announces V2. Local is out of sync, accept.
		{auroria, auroriaGenesis, 245699, 1745000000, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}, nil},

		// Local is before V1, remote announces V1 without knowing about V2. Local is out
		// of sync (remote checksum is a superset of ours), accept.
		{auroria, auroriaGenesis, 46699, 1742000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: 0}, nil},

		// Local is past V2, remote announces V1 but is not aware of further forks. Remote
		// needs a software update.
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV1), Next: 0}, ErrRemoteStale},

		// Local is past V2, remote announces the genesis checksum and is not aware of any
		// fork. Remote needs a software update.
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumGen), Next: 0}, ErrRemoteStale},

		// Local is past V2, remote announces the genesis checksum but expects its next
		// fork at the V2 block instead of the V1 block. Remote is on a different schedule.
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumGen), Next: auroriaForkV2}, ErrRemoteStale},

		// Local is past V2, remote announces an unknown checksum (different genesis or
		// fork schedule).
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(0x12345678), Next: 0}, ErrLocalIncompatibleOrStale},

		// Local is before V2, remote announces an unknown checksum.
		{auroria, auroriaGenesis, 245699, 1745000000, ID{Hash: checksumToBytes(0x12345678), Next: 0}, ErrLocalIncompatibleOrStale},

		// Local is past V2 at some future block 88888888, remote announces V2 + knowledge
		// about a fork at that very block. Local missed that fork, it is incompatible.
		{auroria, auroriaGenesis, 88888888, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: 88888888}, ErrLocalIncompatibleOrStale},

		// Local is one block before V2, remote announces V1 but with a fork at the block
		// local is already on. The fork schedules differ, incompatible.
		{auroria, auroriaGenesis, 245699, 1745000000, ID{Hash: checksumToBytes(auroriaSumV1), Next: 245699}, ErrLocalIncompatibleOrStale},

		//------------------
		// Mainnet (single block fork)
		//------------------

		// Local and remote are both past V2.
		{mainnet, mainnetGenesis, 5596000, recentTime, ID{Hash: checksumToBytes(mainnetSumV2), Next: 0}, nil},

		// Local is one block before V2, remote announces the same checksum and V2.
		{mainnet, mainnetGenesis, 2587199, 1750000000, ID{Hash: checksumToBytes(mainnetSumGen), Next: mainnetForkV2}, nil},

		// Local is one block before V2, remote is already past it. Local is out of sync.
		{mainnet, mainnetGenesis, 2587199, 1750000000, ID{Hash: checksumToBytes(mainnetSumV2), Next: 0}, nil},

		// Local is past V2, remote is still syncing towards it and knows about it.
		{mainnet, mainnetGenesis, 5596000, recentTime, ID{Hash: checksumToBytes(mainnetSumGen), Next: mainnetForkV2}, nil},

		// Local is past V2, remote never heard of V2 (a client without the mainnet V2
		// fork block configured). Remote needs a software update.
		{mainnet, mainnetGenesis, 5596000, recentTime, ID{Hash: checksumToBytes(mainnetSumGen), Next: 0}, ErrRemoteStale},

		// Local is on mainnet, remote is an Auroria node.
		{mainnet, mainnetGenesis, 5596000, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}, ErrLocalIncompatibleOrStale},

		// Local is on Auroria, remote is a mainnet node.
		{auroria, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(mainnetSumV2), Next: 0}, ErrLocalIncompatibleOrStale},

		//------------------
		// Timestamp based tests (Auroria with a hypothetical future Prague time)
		//------------------

		// Local is before Prague (and aware of it), remote announces the same checksum and
		// the same upcoming fork.
		{&timeConfig, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: pragueTime}, nil},

		// Local is before Prague, remote is not yet aware of Prague (e.g. a non updated
		// node before the fork). We do not know if the fork passed for it yet, accept.
		{&timeConfig, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}, nil},

		// Local is before Prague, remote announces a later, unknown fork time.
		{&timeConfig, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: math.MaxUint64}, nil},

		// Local is at Prague, remote announces the Prague checksum.
		{&timeConfig, auroriaGenesis, 9000000, pragueTime, ID{Hash: checksumToBytes(pragueSum), Next: 0}, nil},

		// Local is past Prague, remote is still before it but knows about it. Remote is
		// out of sync, accept.
		{&timeConfig, auroriaGenesis, 9000000, pragueTime + 1, ID{Hash: checksumToBytes(auroriaSumV2), Next: pragueTime}, nil},

		// Local is before Prague, remote is already on Prague. Local is out of sync.
		{&timeConfig, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(pragueSum), Next: 0}, nil},

		// Local is past Prague, remote is not aware of Prague. Remote needs an update.
		{&timeConfig, auroriaGenesis, 9000000, pragueTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: 0}, ErrRemoteStale},

		// Local is before Prague, remote announces a fork at a time local already passed
		// without forking. The fork schedules differ, incompatible.
		{&timeConfig, auroriaGenesis, 2871000, recentTime, ID{Hash: checksumToBytes(auroriaSumV2), Next: recentTime}, ErrLocalIncompatibleOrStale},

		// Local is past Prague, remote announces a checksum with a further, unknown fork
		// already applied on top of Prague.
		{&timeConfig, auroriaGenesis, 9000000, pragueTime, ID{Hash: checksumToBytes(checksumUpdate(pragueSum, math.MaxUint64)), Next: 0}, ErrLocalIncompatibleOrStale},

		// A node that does not have the hypothetical Prague time configured (the current
		// Auroria config) cannot place a Prague peer's checksum: local needs an update.
		{auroria, auroriaGenesis, 9000000, pragueTime, ID{Hash: checksumToBytes(pragueSum), Next: 0}, ErrLocalIncompatibleOrStale},
	}
	for i, tt := range tests {
		filter := newFilter(tt.config, tt.genesis, func() (uint64, uint64) { return tt.head, tt.time })
		if err := filter(tt.id); err != tt.err {
			t.Errorf("test %d: validation error mismatch: have %v, want %v", i, err, tt.err)
		}
	}
}

// Tests that IDs are properly RLP encoded (specifically important because we
// use uint32 to store the hash, but we need to encode it as [4]byte).
func TestEncoding(t *testing.T) {
	tests := []struct {
		id   ID
		want []byte
	}{
		{ID{Hash: checksumToBytes(0), Next: 0}, common.Hex2Bytes("c6840000000080")},
		{ID{Hash: checksumToBytes(0xdeadbeef), Next: 0xBADDCAFE}, common.Hex2Bytes("ca84deadbeef84baddcafe,")},
		{ID{Hash: checksumToBytes(math.MaxUint32), Next: math.MaxUint64}, common.Hex2Bytes("ce84ffffffff88ffffffffffffffff")},
	}
	for i, tt := range tests {
		have, err := rlp.EncodeToBytes(tt.id)
		if err != nil {
			t.Errorf("test %d: failed to encode forkid: %v", i, err)
			continue
		}
		if !bytes.Equal(have, tt.want) {
			t.Errorf("test %d: RLP mismatch: have %x, want %x", i, have, tt.want)
		}
	}
}

// Tests that time-based forks which are active at genesis are not included in
// forkid hash.
func TestTimeBasedForkInGenesis(t *testing.T) {
	var (
		time       = uint64(1690475657)
		genesis    = types.NewBlockWithHeader(&types.Header{Time: time})
		forkidHash = checksumToBytes(crc32.ChecksumIEEE(genesis.Hash().Bytes()))
		config     = func(shanghai, cancun uint64) *params.ChainConfig {
			return &params.ChainConfig{
				ChainID:                 big.NewInt(1337),
				HomesteadBlock:          big.NewInt(0),
				DAOForkBlock:            nil,
				DAOForkSupport:          true,
				EIP150Block:             big.NewInt(0),
				EIP155Block:             big.NewInt(0),
				EIP158Block:             big.NewInt(0),
				ByzantiumBlock:          big.NewInt(0),
				ConstantinopleBlock:     big.NewInt(0),
				PetersburgBlock:         big.NewInt(0),
				IstanbulBlock:           big.NewInt(0),
				MuirGlacierBlock:        big.NewInt(0),
				BerlinBlock:             big.NewInt(0),
				LondonBlock:             big.NewInt(0),
				TerminalTotalDifficulty: big.NewInt(0),
				MergeNetsplitBlock:      big.NewInt(0),
				ShanghaiTime:            &shanghai,
				CancunTime:              &cancun,
				Ethash:                  new(params.EthashConfig),
			}
		}
	)
	tests := []struct {
		config *params.ChainConfig
		want   ID
	}{
		// Shanghai active before genesis, skip
		{config(time-1, time+1), ID{Hash: forkidHash, Next: time + 1}},

		// Shanghai active at genesis, skip
		{config(time, time+1), ID{Hash: forkidHash, Next: time + 1}},

		// Shanghai not active, skip
		{config(time+1, time+2), ID{Hash: forkidHash, Next: time + 1}},
	}
	for _, tt := range tests {
		if have := NewID(tt.config, genesis, 0, time); have != tt.want {
			t.Fatalf("incorrect forkid hash: have %x, want %x", have, tt.want)
		}
	}
}
