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

package params

import (
	"fmt"
	"math"

	"github.com/ethereum/go-ethereum/params/forks"
)

// XertraSecondsPerEpoch is the length of a Xertra beacon chain epoch: 32 slots of 15 seconds.
const XertraSecondsPerEpoch = 15 * 32

// XertraUnscheduledEpoch marks a beacon fork that is not scheduled (FAR_FUTURE_EPOCH).
const XertraUnscheduledEpoch = math.MaxUint64

// XertraBeaconSchedule is the part of a Xertra network's beacon chain (consensus client)
// configuration that the execution fork times must agree with.
type XertraBeaconSchedule struct {
	GenesisTime  uint64 // beacon chain genesis time (equal to Shanghai/Cancun time on Xertra)
	ElectraEpoch uint64 // pairs with PragueTime
	FuluEpoch    uint64 // pairs with OsakaTime
}

var (
	// XertraMainnetBeaconSchedule is the Xertra mainnet beacon chain schedule
	// (prysm-stratis config/params/mainnet_config.go).
	XertraMainnetBeaconSchedule = XertraBeaconSchedule{
		GenesisTime:  1710353050,
		ElectraEpoch: XertraUnscheduledEpoch,
		FuluEpoch:    XertraUnscheduledEpoch,
	}
	// XertraAuroriaBeaconSchedule is the Auroria beacon chain schedule
	// (prysm-stratis config/params/testnet_auroria_config.go).
	XertraAuroriaBeaconSchedule = XertraBeaconSchedule{
		GenesisTime:  1741097967,
		ElectraEpoch: XertraUnscheduledEpoch,
		FuluEpoch:    XertraUnscheduledEpoch,
	}
)

// xertraBeaconSchedule returns the beacon schedule of a Xertra network, or nil for
// any other chain.
func xertraBeaconSchedule(chainID uint64) *XertraBeaconSchedule {
	switch chainID {
	case MainnetChainConfig.ChainID.Uint64():
		return &XertraMainnetBeaconSchedule
	case AuroriaChainConfig.ChainID.Uint64():
		return &XertraAuroriaBeaconSchedule
	}
	return nil
}

// ForkTime returns the execution fork time that corresponds to a beacon fork epoch,
// or nil if the epoch is unscheduled.
func (s *XertraBeaconSchedule) ForkTime(epoch uint64) *uint64 {
	if epoch == XertraUnscheduledEpoch || epoch > (math.MaxUint64-s.GenesisTime)/XertraSecondsPerEpoch {
		return nil
	}
	t := s.GenesisTime + epoch*XertraSecondsPerEpoch
	return &t
}

// CheckXertraForkTimes checks the timestamp forks after Cancun on Xertra mainnet and
// Auroria (other chains are not checked). The consensus client activates every fork
// at the start of an epoch, so an execution fork time that is not
// beacon genesis time + epoch x 480 s splits the two clients at the fork.
//
//   - Every configured fork time after Cancun (Prague, Osaka, BPO1-5, Amsterdam,
//     Bogota, UBT) must lie on an epoch boundary at or after beacon genesis.
//   - PragueTime must equal genesis + ElectraEpoch x 480 and OsakaTime must equal
//     genesis + FuluEpoch x 480 of the built-in beacon schedule (both unset when the
//     epoch is unscheduled). Forks listed in exempt are only checked by the first
//     rule; this is for operator overrides (e.g. --override.osaka) that postpone a
//     fork together with a consensus-client config override.
func (c *ChainConfig) CheckXertraForkTimes(exempt ...forks.Fork) error {
	if c.ChainID == nil || !c.ChainID.IsUint64() {
		return nil
	}
	sched := xertraBeaconSchedule(c.ChainID.Uint64())
	if sched == nil {
		return nil
	}
	for _, f := range []struct {
		name string
		time *uint64
	}{
		{"pragueTime", c.PragueTime},
		{"osakaTime", c.OsakaTime},
		{"bpo1Time", c.BPO1Time},
		{"bpo2Time", c.BPO2Time},
		{"bpo3Time", c.BPO3Time},
		{"bpo4Time", c.BPO4Time},
		{"bpo5Time", c.BPO5Time},
		{"amsterdamTime", c.AmsterdamTime},
		{"bogotaTime", c.BogotaTime},
		{"ubtTime", c.UBTTime},
	} {
		if f.time == nil {
			continue
		}
		if *f.time < sched.GenesisTime || (*f.time-sched.GenesisTime)%XertraSecondsPerEpoch != 0 {
			return fmt.Errorf("invalid Xertra fork time: %s %d is not beacon genesis time %d + a whole number of %d s epochs",
				f.name, *f.time, sched.GenesisTime, XertraSecondsPerEpoch)
		}
	}
	for _, f := range []struct {
		fork   forks.Fork
		name   string
		time   *uint64
		beacon string
		epoch  uint64
	}{
		{forks.Prague, "pragueTime", c.PragueTime, "Electra", sched.ElectraEpoch},
		{forks.Osaka, "osakaTime", c.OsakaTime, "Fulu", sched.FuluEpoch},
	} {
		if containsFork(exempt, f.fork) {
			continue
		}
		want := sched.ForkTime(f.epoch)
		switch {
		case want == nil && f.time != nil:
			return fmt.Errorf("invalid Xertra fork time: %s is %d but the beacon %s fork is not scheduled",
				f.name, *f.time, f.beacon)
		case want != nil && f.time == nil:
			return fmt.Errorf("invalid Xertra fork time: %s is not set but the beacon %s fork is at epoch %d (time %d)",
				f.name, f.beacon, f.epoch, *want)
		case want != nil && *want != *f.time:
			return fmt.Errorf("invalid Xertra fork time: %s is %d, want beacon genesis time %d + %s epoch %d x %d s = %d",
				f.name, *f.time, sched.GenesisTime, f.beacon, f.epoch, XertraSecondsPerEpoch, *want)
		}
	}
	return nil
}

func containsFork(list []forks.Fork, f forks.Fork) bool {
	for _, x := range list {
		if x == f {
			return true
		}
	}
	return false
}
