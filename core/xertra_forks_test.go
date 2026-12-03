package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/consensus/beacon"
	"github.com/ethereum/go-ethereum/consensus/ethash"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
)

// TestXertraPragueOsakaTransition runs a chain derived from the Auroria chain
// config across the Prague and the Osaka activation and checks, on blocks that
// went through full block validation:
//
//   - the chain imports cleanly across both forks,
//   - the StratisMasterNode block forks still behave the same before Prague,
//     between Prague and Osaka and are not re-applied after Osaka,
//   - P256VERIFY (EIP-7951) only exists after Osaka,
//   - the EIP-7825 transaction gas cap only applies after Osaka,
//   - EIP-7702 delegations work after Prague,
//   - EIP-2935 serves the parent block hash after Prague.
//
// Differences to the real Auroria config: the genesis allocation is a test one,
// Prague/Osaka get timestamps (unset on the real network) and the two
// StratisMasterNode fork blocks are moved from 46700/245700 to 3/14 so that they
// are reachable in a short chain. Everything else is taken from AuroriaChainConfig.
func TestXertraPragueOsakaTransition(t *testing.T) {
	const (
		genesisTime = 1741097967 // Auroria genesis time == its Shanghai/Cancun time
		blockTime   = 10         // fixed by the chain maker
		pragueBlock = 10         // first Prague block
		osakaBlock  = 20         // first Osaka block
		forkV1      = 3          // StratisMasterNode V1: before Prague
		forkV2      = 14         // StratisMasterNode V2: between Prague and Osaka
		total       = 26

		preForkBlock   = 5  // before Prague
		pragueTxBlock  = 12 // Prague, before Osaka
		osakaTxBlock   = 22 // Osaka
		osakaTxBlock2  = 23 // Osaka, invalid signature probe
		bigGasLimit    = params.MaxTxGas + 1_000_000
		genesisGasCeil = 30_000_000
	)
	config := *params.AuroriaChainConfig
	config.PragueTime = new(uint64)
	*config.PragueTime = genesisTime + pragueBlock*blockTime
	config.OsakaTime = new(uint64)
	*config.OsakaTime = genesisTime + osakaBlock*blockTime
	config.StratisMasterNodeForkBlock = big.NewInt(forkV1)
	config.StratisMasterNodeForkV2Block = big.NewInt(forkV2)

	// Things that must be inherited from the Auroria config untouched.
	if config.ChainID.Uint64() != 205205 {
		t.Fatalf("unexpected chain id %v", config.ChainID)
	}
	if !config.StratisMasterNodeForkSupport || !config.StratisMasterNodeForkV2Support {
		t.Fatal("StratisMasterNode fork support flags not set on the Auroria config")
	}
	if want := common.HexToAddress("0x0000000000000000000000000000000000001001"); config.DepositContractAddress != want {
		t.Fatalf("deposit contract mismatch: have %v, want %v", config.DepositContractAddress, want)
	}
	if config.BlobScheduleConfig == nil || config.BlobScheduleConfig.Cancun == nil || config.BlobScheduleConfig.Prague == nil {
		t.Fatal("blob schedule incomplete on the Auroria config")
	}
	if err := config.CheckConfigForkOrder(); err != nil {
		t.Fatalf("invalid fork order: %v", err)
	}

	// P256VERIFY test vector from the upstream precompile test data.
	var vectors []struct {
		Input    string
		Expected string
		Name     string
	}
	raw, err := os.ReadFile("vm/testdata/precompiles/p256Verify.json")
	if err != nil {
		t.Fatalf("failed to read p256 vectors: %v", err)
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("failed to parse p256 vectors: %v", err)
	}
	if len(vectors) == 0 || vectors[0].Expected != "0000000000000000000000000000000000000000000000000000000000000001" {
		t.Fatal("first p256 vector is not a valid-signature vector")
	}
	validSig := common.FromHex(vectors[0].Input)
	if len(validSig) != 160 {
		t.Fatalf("unexpected p256 input size %d", len(validSig))
	}
	invalidSig := common.CopyBytes(validSig)
	invalidSig[0] ^= 0xff // different message hash, signature no longer verifies

	var (
		engine  = beacon.New(ethash.NewFaker())
		key1, _ = crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
		key2, _ = crypto.HexToECDSA("8a1f9a8f95be41cd7ccb6168179afb4504aefe388d1e14474d32c45c72ce7b7a")
		addr1   = crypto.PubkeyToAddress(key1.PublicKey)
		addr2   = crypto.PubkeyToAddress(key2.PublicKey)
		funds   = new(big.Int).Mul(big.NewInt(1000), big.NewInt(params.Ether))

		p256Probe    = common.HexToAddress("0x000000000000000000000000000000000000c0de")
		historyProbe = common.HexToAddress("0x000000000000000000000000000000000000d0de")
		delegate     = common.HexToAddress("0x000000000000000000000000000000000000bbbb")
		p256Addr     = common.BytesToAddress([]byte{0x01, 0x00})
	)
	// p256Probe forwards its calldata to the precompile address 0x100 and stores
	// slot0 = RETURNDATASIZE+1 (non-zero proves the probe ran), slot1 = first
	// returned word (zero if nothing was returned).
	p256ProbeCode := []byte{
		byte(vm.CALLDATASIZE), byte(vm.PUSH0), byte(vm.PUSH0), byte(vm.CALLDATACOPY),
		byte(vm.PUSH1), 0x20, // out size
		byte(vm.PUSH2), 0x02, 0x00, // out offset
		byte(vm.CALLDATASIZE),      // in size
		byte(vm.PUSH0),             // in offset
		byte(vm.PUSH2), 0x01, 0x00, // address 0x100
		byte(vm.GAS),
		byte(vm.STATICCALL),
		byte(vm.POP),
		byte(vm.RETURNDATASIZE), byte(vm.PUSH1), 0x01, byte(vm.ADD), byte(vm.PUSH0), byte(vm.SSTORE),
		byte(vm.PUSH2), 0x02, 0x00, byte(vm.MLOAD), byte(vm.PUSH1), 0x01, byte(vm.SSTORE),
		byte(vm.STOP),
	}
	// historyProbe asks the EIP-2935 contract for the hash of block NUMBER-1 and
	// stores slot[NUMBER] = returned word, slot[NUMBER + 2^32] = RETURNDATASIZE+1.
	historyProbeCode := []byte{
		byte(vm.PUSH1), 0x01, byte(vm.NUMBER), byte(vm.SUB), byte(vm.PUSH0), byte(vm.MSTORE),
		byte(vm.PUSH1), 0x20, // out size
		byte(vm.PUSH1), 0x20, // out offset
		byte(vm.PUSH1), 0x20, // in size
		byte(vm.PUSH0), // in offset
		byte(vm.PUSH20),
	}
	historyProbeCode = append(historyProbeCode, params.HistoryStorageAddress.Bytes()...)
	historyProbeCode = append(historyProbeCode,
		byte(vm.GAS),
		byte(vm.STATICCALL),
		byte(vm.POP),
		byte(vm.PUSH1), 0x20, byte(vm.MLOAD), byte(vm.NUMBER), byte(vm.SSTORE),
		byte(vm.RETURNDATASIZE), byte(vm.PUSH1), 0x01, byte(vm.ADD),
		byte(vm.PUSH5), 0x01, 0x00, 0x00, 0x00, 0x00, byte(vm.NUMBER), byte(vm.ADD), byte(vm.SSTORE),
		byte(vm.STOP),
	)
	// delegate stores 0x42 in slot 0x42 of whoever executes it.
	delegateCode := []byte{byte(vm.PUSH1), 0x42, byte(vm.PUSH1), 0x42, byte(vm.SSTORE), byte(vm.STOP)}

	gspec := &Genesis{
		Config:     &config,
		Timestamp:  genesisTime,
		GasLimit:   genesisGasCeil,
		Difficulty: big.NewInt(1),
		BaseFee:    big.NewInt(params.InitialBaseFee),
		Alloc: withSystemContracts(types.GenesisAlloc{
			addr1:        {Balance: funds},
			addr2:        {Balance: funds},
			p256Probe:    {Code: p256ProbeCode, Balance: common.Big0},
			historyProbe: {Code: historyProbeCode, Balance: common.Big0},
			delegate:     {Code: delegateCode, Balance: common.Big0},
		}),
	}
	signer := types.LatestSigner(&config)
	chainID := uint256.MustFromBig(config.ChainID)

	var (
		nonce       uint64
		bigGasErr   error // error of the oversized transaction after Osaka
		bigGasTried bool
	)
	newTx := func(to common.Address, gas uint64, data []byte) *types.Transaction {
		tx := types.MustSignNewTx(key1, signer, &types.DynamicFeeTx{
			ChainID:   config.ChainID,
			Nonce:     nonce,
			To:        &to,
			Gas:       gas,
			GasFeeCap: newGwei(5),
			GasTipCap: big.NewInt(2),
			Data:      data,
		})
		nonce++
		return tx
	}
	_, blocks, _ := GenerateChainWithGenesis(gspec, engine, total, func(i int, b *BlockGen) {
		num := b.Number().Uint64()

		// Upstream v1.17.0: the chain maker only runs the EIP-4788 system call when the
		// beacon root is set explicitly, the state processor always runs it.
		b.SetParentBeaconRoot(common.Hash{})

		// Make sure the forks activate where the test expects them to.
		if have, want := config.IsPrague(b.Number(), b.Timestamp()), num >= pragueBlock; have != want {
			t.Fatalf("block %d: prague active %v, want %v", num, have, want)
		}
		if have, want := config.IsOsaka(b.Number(), b.Timestamp()), num >= osakaBlock; have != want {
			t.Fatalf("block %d: osaka active %v, want %v", num, have, want)
		}
		switch num {
		case preForkBlock:
			b.AddTx(newTx(p256Probe, 200_000, validSig))
			b.AddTx(newTx(historyProbe, 200_000, nil))
			b.AddTx(newTx(addr2, bigGasLimit, nil)) // EIP-7825 not active: accepted

		case pragueTxBlock:
			b.AddTx(newTx(p256Probe, 200_000, validSig))
			b.AddTx(newTx(historyProbe, 200_000, nil))
			b.AddTx(newTx(addr2, bigGasLimit, nil)) // still accepted in Prague

			// EIP-7702: addr2 delegates to the delegate contract, the transaction
			// then calls addr2, which must run the delegate's code.
			auth, err := types.SignSetCode(key2, types.SetCodeAuthorization{
				ChainID: *chainID,
				Address: delegate,
				Nonce:   0,
			})
			if err != nil {
				t.Fatalf("failed to sign authorization: %v", err)
			}
			b.AddTx(types.MustSignNewTx(key1, signer, &types.SetCodeTx{
				ChainID:   chainID,
				Nonce:     nonce,
				To:        addr2,
				Gas:       500_000,
				GasFeeCap: uint256.MustFromBig(newGwei(5)),
				GasTipCap: uint256.NewInt(2),
				AuthList:  []types.SetCodeAuthorization{auth},
			}))
			nonce++

		case osakaTxBlock:
			b.AddTx(newTx(p256Probe, 200_000, validSig))
			b.AddTx(newTx(historyProbe, 200_000, nil))

			// EIP-7825: the same oversized transaction must now be rejected by the
			// state transition. BlockGen.AddTx panics on invalid transactions.
			func() {
				defer func() {
					if r := recover(); r != nil {
						bigGasTried = true
						if err, ok := r.(error); ok {
							bigGasErr = err
						} else {
							t.Fatalf("unexpected panic value: %v", r)
						}
					}
				}()
				tx := types.MustSignNewTx(key1, signer, &types.DynamicFeeTx{
					ChainID:   config.ChainID,
					Nonce:     nonce,
					To:        &addr2,
					Gas:       bigGasLimit,
					GasFeeCap: newGwei(5),
					GasTipCap: big.NewInt(2),
				})
				b.AddTx(tx)
				t.Fatalf("block %d: transaction with gas limit %d was accepted after Osaka", num, uint64(bigGasLimit))
			}()
			// A transaction exactly at the cap is still fine.
			b.AddTx(newTx(addr2, params.MaxTxGas, nil))

		case osakaTxBlock2:
			b.AddTx(newTx(p256Probe, 200_000, invalidSig))
		}
	})
	if !bigGasTried {
		t.Fatal("oversized transaction after Osaka did not fail")
	}
	if !errors.Is(bigGasErr, ErrGasLimitTooHigh) {
		t.Fatalf("oversized transaction after Osaka: have error %v, want %v", bigGasErr, ErrGasLimitTooHigh)
	}

	// 1. The chain must import cleanly through full block validation.
	chain, err := NewBlockChain(rawdb.NewMemoryDatabase(), gspec, engine, &BlockChainConfig{ArchiveMode: true})
	if err != nil {
		t.Fatalf("failed to create chain: %v", err)
	}
	defer chain.Stop()
	if n, err := chain.InsertChain(blocks); err != nil {
		t.Fatalf("block %d: failed to insert into chain: %v", blocks[n].NumberU64(), err)
	}
	if head := chain.CurrentBlock().Number.Uint64(); head != total {
		t.Fatalf("head mismatch: have %d, want %d", head, total)
	}
	for _, b := range blocks {
		prague := b.NumberU64() >= pragueBlock
		if have := b.Header().RequestsHash != nil; have != prague {
			t.Fatalf("block %d: requests hash present %v, want %v", b.NumberU64(), have, prague)
		}
	}
	stateAt := func(num uint64) vm.StateDB {
		header := chain.GetHeaderByNumber(num)
		statedb, err := chain.StateAt(header.Root)
		if err != nil {
			t.Fatalf("block %d: state unavailable: %v", num, err)
		}
		return statedb
	}
	slot := func(num uint64, addr common.Address, key common.Hash) common.Hash {
		return stateAt(num).GetState(addr, key)
	}

	// 1b. StratisMasterNode forks: V1 before Prague, V2 between Prague and Osaka,
	// nothing re-applied afterwards.
	var (
		v1Code = hexutil.MustDecode(params.StratisMasterNodeContractBytecode)
		v2Code = hexutil.MustDecode(params.StratisMasterNodeV2ContractBytecode)
	)
	for _, c := range []struct {
		num  uint64
		want []byte
	}{
		{forkV1 - 1, nil},
		{forkV1, v1Code},
		{pragueBlock, v1Code}, // crossing Prague does not touch it
		{forkV2 - 1, v1Code},
		{forkV2, v2Code},
		{osakaBlock - 1, v2Code},
		{osakaBlock, v2Code}, // crossing Osaka does not touch it
		{total, v2Code},
	} {
		if have := stateAt(c.num).GetCode(params.StratisMasterNodeContract); !bytes.Equal(have, c.want) {
			t.Errorf("block %d: MasterNode contract code mismatch: have %d bytes, want %d bytes", c.num, len(have), len(c.want))
		}
	}
	for _, b := range blocks {
		n := b.NumberU64()
		var want []byte
		switch {
		case n >= forkV1 && n < forkV1+params.StratisMasterNodeExtraRange.Uint64():
			want = params.StratisMasterNodeBlockExtra
		case n >= forkV2 && n < forkV2+params.StratisMasterNodeExtraRange.Uint64():
			want = params.StratisMasterNodeV2BlockExtra
		default:
			continue
		}
		if !bytes.Equal(b.Extra(), want) {
			t.Errorf("block %d: extra-data mismatch: have %x, want %x", n, b.Extra(), want)
		}
	}

	// 2. P256VERIFY at 0x100.
	if p256Addr != common.HexToAddress("0x0000000000000000000000000000000000000100") {
		t.Fatalf("bad p256 address %v", p256Addr)
	}
	var (
		slot0 = common.Hash{}
		slot1 = common.BigToHash(big.NewInt(1))
	)
	for _, c := range []struct {
		num      uint64
		name     string
		retSize  uint64
		retValue uint64
	}{
		{preForkBlock, "valid signature before Prague", 0, 0},
		{pragueTxBlock, "valid signature in Prague (before Osaka)", 0, 0},
		{osakaTxBlock, "valid signature after Osaka", 32, 1},
		{osakaTxBlock2, "invalid signature after Osaka", 0, 0},
	} {
		if have, want := slot(c.num, p256Probe, slot0), common.BigToHash(new(big.Int).SetUint64(c.retSize+1)); have != want {
			t.Errorf("p256, %s (block %d): return data size marker: have %x, want %x", c.name, c.num, have, want)
		}
		if have, want := slot(c.num, p256Probe, slot1), common.BigToHash(new(big.Int).SetUint64(c.retValue)); have != want {
			t.Errorf("p256, %s (block %d): returned word: have %x, want %x", c.name, c.num, have, want)
		}
	}

	// 3. EIP-7825: the oversized transaction is part of the pre-Osaka blocks (and
	// those blocks were accepted above), its rejection after Osaka was asserted
	// while generating the chain.
	for _, num := range []uint64{preForkBlock, pragueTxBlock} {
		var found bool
		for _, tx := range chain.GetBlockByNumber(num).Transactions() {
			found = found || tx.Gas() == bigGasLimit
		}
		if !found {
			t.Errorf("block %d: oversized transaction missing", num)
		}
	}
	for _, tx := range chain.GetBlockByNumber(osakaTxBlock).Transactions() {
		if tx.Gas() > params.MaxTxGas {
			t.Errorf("block %d: contains a transaction with gas limit %d above the cap", uint64(osakaTxBlock), tx.Gas())
		}
	}

	// 4. EIP-7702: delegation set and executed.
	if have := stateAt(pragueTxBlock - 1).GetCode(addr2); len(have) != 0 {
		t.Errorf("addr2 has code before the SetCode transaction: %x", have)
	}
	if have, want := stateAt(pragueTxBlock).GetCode(addr2), types.AddressToDelegation(delegate); !bytes.Equal(have, want) {
		t.Errorf("addr2 delegation mismatch: have %x, want %x", have, want)
	}
	fortyTwo := common.BytesToHash([]byte{0x42})
	if have := slot(pragueTxBlock, addr2, fortyTwo); have != fortyTwo {
		t.Errorf("delegate code did not run in the context of addr2: slot 0x42 = %x", have)
	}

	// 5. EIP-2935: parent hash served by the history contract from Prague on.
	var (
		hashSlot = func(num uint64) common.Hash { return common.BigToHash(new(big.Int).SetUint64(num)) }
		sizeSlot = func(num uint64) common.Hash { return common.BigToHash(new(big.Int).SetUint64(num + 1<<32)) }
	)
	if have := slot(preForkBlock, historyProbe, sizeSlot(preForkBlock)); have == (common.Hash{}) {
		t.Errorf("history probe did not run in block %d", uint64(preForkBlock))
	}
	if have := slot(preForkBlock, historyProbe, hashSlot(preForkBlock)); have != (common.Hash{}) {
		t.Errorf("block %d (before Prague): history contract returned %x, want nothing", uint64(preForkBlock), have)
	}
	for _, num := range []uint64{pragueTxBlock, osakaTxBlock} {
		want := chain.GetHeaderByNumber(num).ParentHash
		if have := slot(num, historyProbe, hashSlot(num)); have != want {
			t.Errorf("block %d: history contract returned %x, want parent hash %x", num, have, want)
		}
		if have, want := slot(num, historyProbe, sizeSlot(num)), common.BigToHash(big.NewInt(33)); have != want {
			t.Errorf("block %d: history contract return size marker: have %x, want %x", num, have, want)
		}
	}
}

// withSystemContracts adds the system contracts that the post-Cancun forks issue
// system calls into (EIP-4788, EIP-2935, EIP-7002, EIP-7251) to a test genesis
// allocation. Upstream v1.17.0 has no shared helper for this (it was added to
// core/blockchain_test.go later), so the test carries its own.
func withSystemContracts(alloc types.GenesisAlloc) types.GenesisAlloc {
	if alloc == nil {
		alloc = types.GenesisAlloc{}
	}
	for addr, account := range (types.GenesisAlloc{
		params.BeaconRootsAddress:        {Nonce: 1, Code: params.BeaconRootsCode, Balance: common.Big0},
		params.HistoryStorageAddress:     {Nonce: 1, Code: params.HistoryStorageCode, Balance: common.Big0},
		params.WithdrawalQueueAddress:    {Nonce: 1, Code: params.WithdrawalQueueCode, Balance: common.Big0},
		params.ConsolidationQueueAddress: {Nonce: 1, Code: params.ConsolidationQueueCode, Balance: common.Big0},
	}) {
		if _, ok := alloc[addr]; !ok {
			alloc[addr] = account
		}
	}
	return alloc
}
