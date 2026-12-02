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
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/params/forks"
)

// TestXertraForkTimes covers test case R-08 on the execution side.
func TestXertraForkTimes(t *testing.T) {
	// The built-in presets must pass as they are.
	for _, cfg := range []*ChainConfig{MainnetChainConfig, AuroriaChainConfig} {
		if err := cfg.CheckXertraForkTimes(); err != nil {
			t.Fatalf("chain %v: preset rejected: %v", cfg.ChainID, err)
		}
		// Beacon genesis time is the Shanghai/Cancun time on both networks.
		sched := xertraBeaconSchedule(cfg.ChainID.Uint64())
		if *cfg.ShanghaiTime != sched.GenesisTime || *cfg.CancunTime != sched.GenesisTime {
			t.Fatalf("chain %v: beacon genesis %d differs from Shanghai/Cancun time", cfg.ChainID, sched.GenesisTime)
		}
	}

	const auroriaGenesis = 1741097967 // not a round number: the arithmetic matters
	epochTime := func(e uint64) *uint64 { v := uint64(auroriaGenesis + e*480); return &v }
	plus := func(p *uint64, d uint64) *uint64 { v := *p + d; return &v }
	auroria := func(mod func(c *ChainConfig)) *ChainConfig {
		c := *AuroriaChainConfig
		mod(&c)
		return &c
	}

	for _, tc := range []struct {
		name          string
		electra, fulu uint64
		cfg           *ChainConfig
		exempt        []forks.Fork
		wantErr       string // empty: must pass
	}{
		{
			name: "both unscheduled", electra: XertraUnscheduledEpoch, fulu: XertraUnscheduledEpoch,
			cfg: AuroriaChainConfig,
		},
		{
			name: "matching epochs", electra: 7000, fulu: 7300,
			cfg: auroria(func(c *ChainConfig) { c.PragueTime, c.OsakaTime = epochTime(7000), epochTime(7300) }),
		},
		{
			name: "prague one second late", electra: 7000, fulu: XertraUnscheduledEpoch,
			cfg:     auroria(func(c *ChainConfig) { c.PragueTime = plus(epochTime(7000), 1) }),
			wantErr: "pragueTime 1744457968 is not beacon genesis time",
		},
		{
			name: "prague a slot late", electra: 7000, fulu: XertraUnscheduledEpoch,
			cfg:     auroria(func(c *ChainConfig) { c.PragueTime = plus(epochTime(7000), 15) }),
			wantErr: "pragueTime 1744457982 is not beacon genesis time",
		},
		{
			name: "prague on the grid but wrong epoch", electra: 7000, fulu: XertraUnscheduledEpoch,
			cfg:     auroria(func(c *ChainConfig) { c.PragueTime = epochTime(7001) }),
			wantErr: "want beacon genesis time 1741097967 + Electra epoch 7000 x 480 s = 1744457967",
		},
		{
			name: "prague set, electra unscheduled", electra: XertraUnscheduledEpoch, fulu: XertraUnscheduledEpoch,
			cfg:     auroria(func(c *ChainConfig) { c.PragueTime = epochTime(7000) }),
			wantErr: "pragueTime is 1744457967 but the beacon Electra fork is not scheduled",
		},
		{
			name: "electra scheduled, prague unset", electra: 7000, fulu: XertraUnscheduledEpoch,
			cfg:     AuroriaChainConfig,
			wantErr: "pragueTime is not set but the beacon Electra fork is at epoch 7000 (time 1744457967)",
		},
		{
			name: "osaka wrong epoch", electra: 7000, fulu: 7300,
			cfg:     auroria(func(c *ChainConfig) { c.PragueTime, c.OsakaTime = epochTime(7000), epochTime(7299) }),
			wantErr: "osakaTime is 1744601487, want beacon genesis time 1741097967 + Fulu epoch 7300",
		},
		{
			name: "osaka override on the grid (postponed)", electra: 7000, fulu: 7300,
			cfg:    auroria(func(c *ChainConfig) { c.PragueTime, c.OsakaTime = epochTime(7000), epochTime(7400) }),
			exempt: []forks.Fork{forks.Osaka},
		},
		{
			name: "osaka override off the grid", electra: 7000, fulu: 7300,
			cfg:     auroria(func(c *ChainConfig) { c.PragueTime, c.OsakaTime = epochTime(7000), plus(epochTime(7400), 12) }),
			exempt:  []forks.Fork{forks.Osaka},
			wantErr: "osakaTime 1744649979 is not beacon genesis time",
		},
		{
			name: "bpo off the grid", electra: XertraUnscheduledEpoch, fulu: XertraUnscheduledEpoch,
			cfg:     auroria(func(c *ChainConfig) { c.BPO1Time = plus(epochTime(9000), 240) }),
			wantErr: "bpo1Time 1745418207 is not beacon genesis time",
		},
		{
			name: "before beacon genesis", electra: XertraUnscheduledEpoch, fulu: XertraUnscheduledEpoch,
			cfg: auroria(func(c *ChainConfig) {
				v := uint64(auroriaGenesis - 480)
				c.AmsterdamTime = &v
			}),
			wantErr: "amsterdamTime 1741097487 is not beacon genesis time",
		},
		{
			name: "other chains are not checked", electra: 7000, fulu: XertraUnscheduledEpoch,
			cfg: auroria(func(c *ChainConfig) { c.ChainID = big.NewInt(205999); c.PragueTime = plus(epochTime(7000), 1) }),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := XertraAuroriaBeaconSchedule
			defer func() { XertraAuroriaBeaconSchedule = saved }()
			XertraAuroriaBeaconSchedule.ElectraEpoch, XertraAuroriaBeaconSchedule.FuluEpoch = tc.electra, tc.fulu

			err := tc.cfg.CheckXertraForkTimes(tc.exempt...)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr != "" && err == nil:
				t.Fatalf("expected error containing %q, got none", tc.wantErr)
			case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
				t.Fatalf("error %q does not contain %q", err, tc.wantErr)
			}
		})
	}
}
