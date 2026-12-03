package miner

import (
	"bytes"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/consensus/ethash"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
)

// TestBuildPayloadStratisMasterNodeForks builds the blocks at the two
// StratisMasterNode fork heights with the miner and imports them through the
// regular block processing path. The import only succeeds if the miner applied
// the MasterNode contract replacement and therefore sealed the same state root
// the state processor computes.
func TestBuildPayloadStratisMasterNodeForks(t *testing.T) {
	config := *params.TestChainConfig
	config.StratisMasterNodeForkSupport = true
	config.StratisMasterNodeForkBlock = big.NewInt(1)
	config.StratisMasterNodeForkV2Support = true
	config.StratisMasterNodeForkV2Block = big.NewInt(12)

	// V2 is placed after the V1 extra-data range [1, 11), the two ranges must not overlap.
	w, b := newTestWorker(t, &config, ethash.NewFaker(), rawdb.NewMemoryDatabase(), 0)

	var (
		v1Code = hexutil.MustDecode(params.StratisMasterNodeContractBytecode)
		v2Code = hexutil.MustDecode(params.StratisMasterNodeV2ContractBytecode)
	)
	type step struct {
		extra []byte
		code  []byte
	}
	var steps []step
	for n := 1; n <= 12; n++ {
		switch {
		case n <= 10:
			steps = append(steps, step{params.StratisMasterNodeBlockExtra, v1Code})
		case n == 11:
			steps = append(steps, step{nil, v1Code})
		default:
			steps = append(steps, step{params.StratisMasterNodeV2BlockExtra, v2Code})
		}
	}
	timestamp := uint64(time.Now().Unix())
	for i, step := range steps {
		if err := w.SetExtra(step.extra); err != nil {
			t.Fatalf("step %d: failed to set extra-data: %v", i, err)
		}
		args := &BuildPayloadArgs{
			Parent:       b.chain.CurrentBlock().Hash(),
			Timestamp:    timestamp + uint64(i),
			Random:       common.Hash{},
			FeeRecipient: common.HexToAddress("0xdeadbeef"),
		}
		payload, err := w.buildPayload(args, false)
		if err != nil {
			t.Fatalf("step %d: failed to build payload: %v", i, err)
		}
		payload.ResolveFull()

		payload.lock.Lock()
		block := payload.full
		payload.lock.Unlock()
		if block == nil {
			t.Fatalf("step %d: no full block was built", i)
		}
		if _, err := b.chain.InsertChain(types.Blocks{block}); err != nil {
			t.Fatalf("step %d: miner-built block %d rejected on import: %v", i, block.NumberU64(), err)
		}
		head := b.chain.CurrentBlock()
		if head.Number.Uint64() != uint64(i+1) {
			t.Fatalf("step %d: head mismatch: have %d, want %d", i, head.Number, i+1)
		}
		statedb, err := b.chain.StateAt(head.Root)
		if err != nil {
			t.Fatalf("step %d: state unavailable: %v", i, err)
		}
		if have := statedb.GetCode(params.StratisMasterNodeContract); !bytes.Equal(have, step.code) {
			t.Fatalf("step %d: MasterNode contract code mismatch: have %d bytes, want %d bytes", i, len(have), len(step.code))
		}
	}
}
