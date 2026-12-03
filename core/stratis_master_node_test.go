package core

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/consensus/ethash"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
)

// TestStratisMasterNodeForks checks that both StratisMasterNode hard forks are
// applied at their fork blocks by the chain maker and by the state processor
// (the imported chain must reach the same state roots), that the MasterNode
// contract bytecode is swapped exactly at the fork blocks and that the
// fork-specific extra-data is required in the [fork, fork+10) range.
func TestStratisMasterNodeForks(t *testing.T) {
	var (
		forkV1 = big.NewInt(3)
		forkV2 = big.NewInt(16)
		total  = 30
	)
	newSpec := func(support bool) *Genesis {
		conf := *params.NonActivatedConfig
		conf.HomesteadBlock = big.NewInt(0)
		conf.StratisMasterNodeForkBlock = forkV1
		conf.StratisMasterNodeForkSupport = support
		conf.StratisMasterNodeForkV2Block = forkV2
		conf.StratisMasterNodeForkV2Support = support
		return &Genesis{BaseFee: big.NewInt(params.InitialBaseFee), Config: &conf}
	}
	gspec := newSpec(true)
	_, blocks, _ := GenerateChainWithGenesis(gspec, ethash.NewFaker(), total, func(i int, gen *BlockGen) {})

	// Extra-data must be set on the fork ranges only.
	for _, b := range blocks {
		n := b.NumberU64()
		var want []byte
		switch {
		case n >= forkV1.Uint64() && n < forkV1.Uint64()+params.StratisMasterNodeExtraRange.Uint64():
			want = params.StratisMasterNodeBlockExtra
		case n >= forkV2.Uint64() && n < forkV2.Uint64()+params.StratisMasterNodeExtraRange.Uint64():
			want = params.StratisMasterNodeV2BlockExtra
		}
		if want != nil && !bytes.Equal(b.Extra(), want) {
			t.Fatalf("block %d: extra-data mismatch: have %x, want %x", n, b.Extra(), want)
		}
	}

	// Import through the state processor: state roots must match the chain maker.
	chain, err := NewBlockChain(rawdb.NewMemoryDatabase(), newSpec(true), ethash.NewFaker(), nil)
	if err != nil {
		t.Fatalf("failed to create chain: %v", err)
	}
	defer chain.Stop()
	if n, err := chain.InsertChain(blocks); err != nil {
		t.Fatalf("block %d: failed to import fork chain: %v", n+1, err)
	}
	codeAt := func(num uint64) []byte {
		header := chain.GetHeaderByNumber(num)
		statedb, err := chain.StateAt(header.Root)
		if err != nil {
			t.Fatalf("block %d: state unavailable: %v", num, err)
		}
		return statedb.GetCode(params.StratisMasterNodeContract)
	}
	var (
		v1Code = hexutil.MustDecode(params.StratisMasterNodeContractBytecode)
		v2Code = hexutil.MustDecode(params.StratisMasterNodeV2ContractBytecode)
	)
	if bytes.Equal(v1Code, v2Code) {
		t.Fatal("V1 and V2 MasterNode bytecode are identical")
	}
	checks := []struct {
		num  uint64
		want []byte
	}{
		{forkV1.Uint64() - 1, nil},
		{forkV1.Uint64(), v1Code},
		{forkV2.Uint64() - 1, v1Code},
		{forkV2.Uint64(), v2Code},
		{uint64(total), v2Code},
	}
	for _, c := range checks {
		if have := codeAt(c.num); !bytes.Equal(have, c.want) {
			t.Errorf("block %d: MasterNode contract code mismatch: have %d bytes, want %d bytes", c.num, len(have), len(c.want))
		}
	}

	// A node that does not support the forks must reject the pro-fork chain,
	// both by extra-data and (if that were bypassed) by state root.
	conChain, err := NewBlockChain(rawdb.NewMemoryDatabase(), newSpec(false), ethash.NewFaker(), nil)
	if err != nil {
		t.Fatalf("failed to create contra-fork chain: %v", err)
	}
	defer conChain.Stop()
	if _, err := conChain.InsertChain(blocks); err == nil {
		t.Fatal("contra-fork chain accepted pro-fork blocks")
	}
	if head := conChain.CurrentBlock().Number.Uint64(); head != forkV1.Uint64()-1 {
		t.Fatalf("contra-fork chain head mismatch: have %d, want %d", head, forkV1.Uint64()-1)
	}

	// And a pro-fork node must reject blocks without the fork extra-data.
	_, conBlocks, _ := GenerateChainWithGenesis(newSpec(false), ethash.NewFaker(), int(forkV1.Int64()), func(i int, gen *BlockGen) {})
	proChain, err := NewBlockChain(rawdb.NewMemoryDatabase(), newSpec(true), ethash.NewFaker(), nil)
	if err != nil {
		t.Fatalf("failed to create pro-fork chain: %v", err)
	}
	defer proChain.Stop()
	if _, err := proChain.InsertChain(types.Blocks(conBlocks)); err == nil {
		t.Fatal("pro-fork chain accepted contra-fork blocks")
	}
}
