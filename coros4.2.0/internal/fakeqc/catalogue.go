package fakeqc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
)

// Catalogue is the unit's ModelRepo.xml (protocol.md 7.8), made up for tests.
// It describes two models of the default presets, 4000 and 7000, and two that
// aren't in them: 7001, a clone of 7000, and 7100, whose parameter 1 chooses a
// sidechain source. Blocks have five parameters, one more than described here.
const Catalogue = `<?xml version="1.0" encoding="UTF-8"?>
<Models>
  <Category id="1" name="Test Amps">
    <Model id="4000" name="Test Amp" tm="Imaginary Amp 100">
      <Padding top="1"/>
      <Parameter name="GAIN" type="float" min="0" max="10" defaultValue="5" units=""/>
      <Parameter name="BASS" type="float" min="MIN_EQ_DB" max="MAX_EQ_DB" defaultValue="0" units=" dB "/>
      <Parameter name="BRIGHT" type="switch" min="0" max="1" defaultValue="0" steps="2" stepNames="Off,On"/>
      <Parameter name="TRIM" type="float" min="MIN_INPUT_TRIM" max="MAX_INPUT_TRIM" defaultValue="0" units="dB"/>
    </Model>
  </Category>
  <Category id="2" name="Test Dynamics">
    <Model id="7000" name="Test Gate" tm="">
      <Parameter name="THRESHOLD" type="float" min="-90" max="0" skew=" 0.6 " defaultValue="-60" units="dB"/>
      <Parameter name="MODE" type="comboBox" min="0" max="2" defaultValue="1" steps="3" stepNames="Soft,Medium,Hard"/>
      <Parameter name="REDUCTION" type="grMeter" min="-60" max="0" units="dB"/>
      <Parameter name="HOLD" type="float" xValues="0,0.5,1" yValues="0,100,1000" defaultValue="0.25" units="ms"/>
    </Model>
    <Model id="7001" name="Test Gate Deluxe" tm="" clones="7000">
      <Parameter name="SENSITIVITY" type="float" replaces="0" min="-90" max="0" skew="0.6" defaultValue="-40" units="dB"/>
    </Model>
    <Model id="7100" name="Test Ducker" tm="">
      <Parameter name="DEPTH" type="float" min="0" max="100" defaultValue="50" units="%"/>
      <Parameter name="SOURCE" type="comboBox" min="0" max="2" defaultValue="0" steps="3" stepNames="A,B,C" dynamic="true"/>
    </Model>
  </Category>
</Models>
`

// defaultCatalogue packs Catalogue with a comment that brings it to the
// observed size, so that the reply fills about 500 reports as on hardware
// (protocol.md 3.5).
var defaultCatalogue = sync.OnceValue(func() []byte {
	var sb strings.Builder
	sb.WriteString(Catalogue)
	sb.WriteString("<!-- ")
	for r := rand.New(rand.NewPCG(1, 2)); sb.Len() < 105_000; {
		sb.WriteString(strconv.FormatUint(r.Uint64(), 36))
	}
	sb.WriteString(" -->\n")
	return PackCatalogue(sb.String())
})

// PackCatalogue packs the text of a ModelRepo.xml as a model_repo_payload.
func PackCatalogue(xml string) []byte { return PackFile("ModelRepo.xml", xml) }

// PackFile returns a gzipped tar archive with one file.
func PackFile(name, content string) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	check(tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}))
	_, err := tw.Write([]byte(content))
	check(err)
	check(tw.Close())
	check(zw.Close())
	return buf.Bytes()
}

// check panics on errors that writing to memory can't cause.
func check(err error) {
	if err != nil {
		panic(err)
	}
}
