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
	"testing"

	ethparams "github.com/ethereum/go-ethereum/params"
)

// TestXertraLightConfigMatchesForkSchedule checks that the light-client beacon configs carry the
// same genesis time and Electra / Fulu epochs as the schedule the execution fork times are checked
// against (test case R-08).
func TestXertraLightConfigMatchesForkSchedule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		light *ChainConfig
		sched ethparams.XertraBeaconSchedule
	}{
		{"mainnet", MainnetLightConfig, ethparams.XertraMainnetBeaconSchedule},
		{"auroria", AuroriaLightConfig, ethparams.XertraAuroriaBeaconSchedule},
	} {
		if tc.light.GenesisTime != tc.sched.GenesisTime {
			t.Errorf("%s: light genesis time %d, schedule %d", tc.name, tc.light.GenesisTime, tc.sched.GenesisTime)
		}
		epochs := map[string]uint64{}
		for _, f := range tc.light.Forks {
			epochs[f.Name] = f.Epoch
		}
		if e, ok := epochs["ELECTRA"]; !ok || e != tc.sched.ElectraEpoch {
			t.Errorf("%s: light ELECTRA epoch %d (present %v), schedule %d", tc.name, e, ok, tc.sched.ElectraEpoch)
		}
		if e, ok := epochs["FULU"]; !ok || e != tc.sched.FuluEpoch {
			t.Errorf("%s: light FULU epoch %d (present %v), schedule %d", tc.name, e, ok, tc.sched.FuluEpoch)
		}
	}
}
