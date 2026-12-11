package ghost

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/svanichkin/saycore/face"
)

func TestAccent(t *testing.T) {
	t.Cleanup(func() { SetAccent(nil) })
	if Accent() != [3]int{0, 255, 255} {
		t.Fatalf("the core's own accent %v, want cyan", Accent())
	}
	SetAccent(func() [3]int { return [3]int{1, 2, 3} })
	if Accent() != [3]int{1, 2, 3} {
		t.Fatalf("the app's accent %v", Accent())
	}
	SetAccent(nil)
	if Accent() != [3]int{0, 255, 255} {
		t.Fatalf("the accent taken back %v", Accent())
	}
}

func TestTry(t *testing.T) {
	t.Cleanup(func() { Try(true, "", Cover()); Try(false, "", Fill()); tried.cover, tried.fill = "", "" })
	Try(true, CoverFace, "")
	Try(false, FillMosaic, "")
	if c, f := Tried(); c != CoverFace || f != FillMosaic {
		t.Fatalf("tried %q %q", c, f)
	}
	Try(true, "", CoverEyes) // the cursor left another one: this one stays
	if c, _ := Tried(); c != CoverFace {
		t.Fatalf("a late leave took back %q", c)
	}
	Try(true, "", CoverFace)
	Try(false, "", FillMosaic)
	if c, f := Tried(); c != "" || f != "" {
		t.Fatalf("not taken back: %q %q", c, f)
	}
}

// loadIn loads the voices from a new file in a test's folder.
func loadIn(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "say-ghost.json")
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSamples(t *testing.T) {
	loadIn(t)
	male, female := embedded("male"), embedded("female")
	if len(male) == 0 || len(female) == 0 || slices.Equal(male, female) {
		t.Fatal("the embedded samples")
	}
	if embedded("none") != nil {
		t.Fatal("a sample of none")
	}
	if Sample() != SampleMale || !slices.Equal(SamplePCM(), male) {
		t.Fatal("the first sample is not the male one")
	}
	if !slices.Equal(SampleOf(SampleOwn), male) {
		t.Fatal("no own sample yet: not the male one")
	}
	if !slices.Equal(NamePCM("ghost"), embedded("ghost-male")) || !slices.Equal(NamePCM("u2"), male) {
		t.Fatal("the names said in the male voice")
	}
	SetSample(SampleFemale)
	SetSample(SampleFemale) // the same: nothing written
	if !slices.Equal(SamplePCM(), female) || !slices.Equal(NamePCM("robot"), embedded("robot-female")) {
		t.Fatal("the female sample")
	}
	own := []int16{1, -2, 32767, -32768}
	if err := SaveOwnSample(own); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(OwnSample(), own) || !slices.Equal(SampleOf(SampleOwn), own) {
		t.Fatalf("own sample %v", OwnSample())
	}
	SetSample(SampleOwn)
	if !slices.Equal(NamePCM("ghost"), embedded("ghost-male")) {
		t.Fatal("our own sample: the names not in the male voice")
	}
	if err := os.Remove(OwnSamplePath()); err != nil {
		t.Fatal(err)
	}
	if OwnSample() != nil {
		t.Fatal("an own sample of no file")
	}

	store.Lock()
	store.path = ""
	store.Unlock()
	if OwnSamplePath() != "" || OwnSample() != nil {
		t.Fatal("an own sample with no settings' file")
	}
	if err := SaveOwnSample(own); err != os.ErrInvalid {
		t.Fatalf("saved with no settings' file: %v", err)
	}
	SetFor("x", true) // kept nowhere, and no error
}

func TestFor(t *testing.T) {
	path := loadIn(t)
	if For("a") {
		t.Fatal("ghost mode before any call")
	}
	SetFor("a", true)
	SetFor("a", true) // the same
	SetFor("b", false)
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	if !For("a") || For("b") {
		t.Fatal("ghost mode by address after reload")
	}
	SetFor("a", false)
	if For("a") {
		t.Fatal("ghost mode not turned off")
	}
}

func TestVoicesEdges(t *testing.T) {
	path := loadIn(t)
	if _, ok := Get("none"); ok {
		t.Fatal("a voice of none")
	}
	if _, ok := Factory("none"); ok {
		t.Fatal("factory values of none")
	}
	if v, ok := Factory("robot"); !ok || v.Params() != builtin["robot"].Params() {
		t.Fatal("the robot's factory values")
	}
	if ChosenParams() != builtin["ghost"].Params() {
		t.Fatal("the ghost's mask is not the chosen one's")
	}
	store.Lock()
	store.s.Voice = "gone" // no such voice: the ghost's
	store.Unlock()
	if ChosenParams() != builtin["ghost"].Params() {
		t.Fatal("no voice chosen: not the ghost's mask")
	}
	if (Values{}).Params() != builtin["ghost"].Params() {
		t.Fatal("no knobs: not the ghost's")
	}
	if knob("none").Key != "" {
		t.Fatal("a knob of none")
	}
	for _, k := range Knobs {
		for _, v := range k.Values {
			if k.Format(v) == "" {
				t.Fatalf("%s %v shown as nothing", k.Key, v)
			}
		}
	}
	if Knobs[0].Format(55) != "55 Hz" || Knobs[1].Format(1.05) != "×1.05" || Knobs[2].Format(0.15) != "15%" ||
		Knobs[8].Format(SourceNoise) != "noise" || Knobs[9].Format(5) != "5" {
		t.Fatal("the knobs' values shown")
	}

	// a voice in the file with no knobs: they are made
	if err := os.WriteFile(path, []byte(`{"voices":[{"id":"u2","n":2}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	if v, ok := Get("u2"); !ok || v.Values == nil {
		t.Fatalf("u2 %+v", v)
	}
}

func TestLoadBroken(t *testing.T) {
	dir := t.TempDir()
	if err := Load(dir); err == nil { // a folder: not read
		t.Fatal("a folder read as the settings")
	}
	if Chosen() != "ghost" {
		t.Fatal("not read: not the built-in voices")
	}

	path := filepath.Join(dir, "say-ghost.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Load(path); err == nil {
		t.Fatal("a broken file read")
	}
	if _, err := os.Stat(path + ".bad"); err != nil {
		t.Fatal("the broken file not kept aside")
	}
	SetSample(SampleFemale)
	if b, err := os.ReadFile(path); err != nil || len(b) < 2 {
		t.Fatalf("not written anew: %q %v", b, err)
	}

	// kept aside where it cannot be: nothing written over it
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + ".bad"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path+".bad", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Load(path); err == nil {
		t.Fatal("a broken file read")
	}
	SetSample(SampleMale)
	if b, _ := os.ReadFile(path); string(b) != "{" {
		t.Fatalf("the broken file written over: %q", b)
	}

	// not written: a folder where the new file goes
	path = loadIn(t)
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	SetSample(SampleFemale)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("written through a folder")
	}
}

// The mask's every sound: square, pulse and noise sources, steps, the
// whisper, formants up, the radio, the tremolo and the echo, changed as it
// plays.
func TestMaskEverySound(t *testing.T) {
	p := builtin["robot"].Params()
	p.Source, p.Steps = SourceSquare, 2
	p.WarpLo, p.WarpHi = 1.2, 1.2
	p.FricZC, p.FricMix = 0, 0.3
	p.Radio, p.Tremolo, p.Echo = 0.5, 0.5, 0.5
	m := NewMask(1, p)
	run := func() {
		t.Helper()
		pcm := voiceLike(Rate / 2)
		m.Process(pcm)
		loud := false
		for _, v := range pcm {
			loud = loud || v != 0
		}
		if !loud {
			t.Fatalf("silence of source %d", m.p.Source)
		}
	}
	run()
	for _, src := range []int{SourcePulse, SourceNoise} {
		p.Source = src
		m.SetParams(p)
		run()
		if m.p.Source != src {
			t.Fatalf("source %d not taken", src)
		}
	}
	if wave(SourceSquare, 0.2, 100) != 1 || wave(SourceSquare, 0.7, 100) != -1 ||
		wave(SourcePulse, 0, 100) != math.Sqrt(Rate/100) || wave(SourcePulse, 0.5, 100) != 0 {
		t.Fatal("the waves")
	}
}

func TestEyesEdges(t *testing.T) {
	t.Cleanup(func() { SetTilt(false) })
	e := NewEyes()
	if out, shown := e.Frame(nil, 0, 0, 0); out != nil || shown {
		t.Fatal("a frame of nothing")
	}
	if out, _ := e.Frame(make([]byte, 5), 4, 4, 0); out != nil {
		t.Fatal("a short frame")
	}

	// a person lost a frame and found again where they were
	f := []face.Face{faceAt(80, 60)}
	frames := [][]face.Face{}
	for range eyesSteady {
		frames = append(frames, f)
	}
	frames = append(frames, nil, f, f) // sure again on the second
	if shown, _, _ := eyesOf(t, e, 0, frames...); !shown {
		t.Fatal("found again: not shown")
	}
	if r := e.Rects(); len(r) != 1 || r[0].X1 <= r[0].X0 {
		t.Fatalf("rects %+v", r)
	}

	// tried in place of the settings'
	e = NewEyes()
	e.CoverAs, e.FillAs = CoverFace, FillNoise
	e.Noise = func(w, h int) []byte { return nil } // none made: black
	if e.coverNow() != CoverFace || e.fillNow() != FillNoise {
		t.Fatal("not the tried ones")
	}
	_, out, _ := eyesOf(t, e, 0, f, f, f)
	if !covered(out, 80, 60) {
		t.Fatal("no noise: not black")
	}

	// tilted eyes not trusted: the face's level box joined to the turned one
	SetTilt(true)
	e = NewEyes()
	weak := faceAt(80, 60)
	weak.Score = 0.75
	weak.Eyes[1][1] += 4
	_, out, _ = eyesOf(t, e, 0, []face.Face{weak}, []face.Face{weak}, []face.Face{weak})
	if !covered(out, 80, 60) || e.Rects()[0].A == 0 {
		t.Fatal("a tilted face not trusted")
	}

	// a mosaic of a box off the frame changes nothing
	p := make([]byte, 3*10*10)
	mosaic(p, 10, 10, Box{X0: 20, Y0: 20, X1: 30, Y1: 30})
	if slices.ContainsFunc(p, func(b byte) bool { return b != 0 }) {
		t.Fatal("a mosaic off the frame")
	}
}
