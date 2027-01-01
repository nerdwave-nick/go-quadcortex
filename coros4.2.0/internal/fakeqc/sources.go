package fakeqc

import (
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
)

// The unit's sidechain sources (protocol.md 7.9): "Off", two inputs, then
// every block but the one that chooses, as "Block <hash>" with its place.

// fillSources puts the list for the block at r, c into p.
func (u *Unit) fillSources(r, c int, p *pb.Param) {
	p.DynamicSteps = []string{"Off", "Input 1", "Input 2"}
	p.DynamicMetadata = []string{"", "", ""}
	for i, ch := range u.live.Chains {
		for j, m := range ch.Models {
			if m.GetHash() == 0 || (i == r && j == c) {
				continue
			}
			p.DynamicSteps = append(p.DynamicSteps, fmt.Sprintf("Block %d", m.GetHash()))
			p.DynamicMetadata = append(p.DynamicMetadata, fmt.Sprintf("R%d C%d", i+1, j+1))
		}
	}
	p.DynamicIcons = make([]string, len(p.DynamicSteps))
}

// eachSidechain calls f for every block of p that chooses a source.
func eachSidechain(p *pb.BinaryPreset, f func(r, c int, p *pb.Param)) {
	for r, ch := range p.Chains {
		for c, m := range ch.Models {
			if m.GetHash() == SidechainHash {
				f(r, c, m.Params[SidechainParam])
			}
		}
	}
}

// livePreset returns the live preset as the unit sends it, lists included.
// u.live has none, so that they don't count as unsaved changes.
func (u *Unit) livePreset() *pb.BinaryPreset {
	p := proto.Clone(u.live).(*pb.BinaryPreset)
	eachSidechain(p, u.fillSources)
	return p
}

// sendSources sends, after a block was added or removed, each list in a Grid
// of its own, along with the value.
func (u *Unit) sendSources(rid uint64) {
	eachSidechain(u.live, func(r, c int, live *pb.Param) {
		p := &pb.Param{Index: proto.Uint32(SidechainParam)}
		v := live.ParamValues[0]
		if live.GetSceneMode() {
			v = live.ParamValues[u.scene]
		}
		p.ParamValues = []*pb.ParamValue{proto.Clone(v).(*pb.ParamValue)}
		u.fillSources(r, c, p)
		u.send(withID(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{
			Row:    proto.Uint32(uint32(r)),
			Models: []*pb.Model{{Column: proto.Uint32(uint32(c)), Params: []*pb.Param{p}}},
		}}}), rid))
	})
}
