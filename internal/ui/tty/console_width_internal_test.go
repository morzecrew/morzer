package tty

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// wideConsole is a console with the detail beside the list, width columns wide.
func wideConsole(t *testing.T, width int, load func() (DetailWidth, error), save func(DetailWidth) error) *consoleModel {
	t.Helper()
	m := newTestConsole(t, width, 40, nil)
	listed(m, entries("demo"), nil)
	m.saveWidth = save
	m.startWidth(load)
	return m
}

func keptWidth(w DetailWidth) func() (DetailWidth, error) {
	return func() (DetailWidth, error) { return w, nil }
}

// Normal is spec 0086 row 1's 45%, at least 56, and the least of each leaves a list.
func TestTheDetailIsAsWideAsChosen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kept  DetailWidth
		width int
		want  int
	}{
		{"none kept", "", 170, 63},
		{"normal", DetailNormal, 170, 63}, {"normal at its least", DetailNormal, 150, 56},
		{"narrow", DetailNarrow, 170, 45}, {"narrow at its least", DetailNarrow, 150, 44},
		{"wide", DetailWide, 170, 85}, {"wide on a small terminal", DetailWide, 150, 73},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := wideConsole(t, tc.width, keptWidth(tc.kept), nil)
			lay := m.layout()
			assert.Equal(t, tc.want, lay.detail.w)
			assert.Equal(t, tc.width-placesW, lay.list.w+lay.detail.w)
			assert.Empty(t, m.notice)
		})
	}
}

// What the setting is for: on the machine list, a release cut at normal is whole at
// narrow, with everything beside it.
func TestANarrowDetailLeavesTheListItsReleases(t *testing.T) {
	const release = "0.0.1-dev.185.gabc1234"
	m := goldenEvery(t)
	m.Update(tea.WindowSizeMsg{Width: 166, Height: 40})
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": summary("alpha", release, ""), "beta": summary("beta", "0.43.1", "")}, nil)
	m.goScope("")
	m.jumpTo(viewOverview)
	list := func() string { return columnText(m, paneTable) }
	require.NotContains(t, list(), release)
	hit(m, "w", "w")
	require.Equal(t, DetailNarrow, m.detailW)
	assert.Contains(t, list(), release)
	assert.Contains(t, list(), "Checks")
}

func TestWGoesThroughTheWidthsAndKeepsEach(t *testing.T) {
	var kept []DetailWidth
	m := wideConsole(t, 170, nil, func(w DetailWidth) error { kept = append(kept, w); return nil })
	for _, want := range []DetailWidth{DetailWide, DetailNarrow, DetailNormal} {
		cmd := m.key("w")
		assert.Equal(t, want, m.detailW)
		require.NotNil(t, cmd)
		m.Update(cmd())
		assert.Empty(t, m.outcome, "the screen shows it, and no row moves")
	}
	assert.Equal(t, []DetailWidth{DetailWide, DetailNarrow, DetailNormal}, kept)
}

func TestSettingsPicksTheWidth(t *testing.T) {
	var kept DetailWidth
	m := wideConsole(t, 170, nil, func(w DetailWidth) error { kept = w; return nil })
	m.jumpTo(viewMorzer)
	m.nav.list(int(viewMorzer)).key = detailKey
	assert.Regexp(t, `Detail width +normal`, columnText(m, paneTable))
	bs := m.buttons()
	require.Len(t, bs, 3)
	assert.Equal(t, "Normal, in use", bs[1].label)
	m.Update(bs[0].press()())
	assert.Equal(t, DetailNarrow, kept)
	assert.Regexp(t, `Detail width +narrow`, columnText(m, paneTable))
}

// Where the detail is under the list the choice is kept all the same, and said to
// change nothing here.
func TestAWidthChosenOnASmallerTerminalSaysWhereItShows(t *testing.T) {
	m := wideConsole(t, 149, nil, func(DetailWidth) error { return nil })
	before := m.layout()
	m.Update(m.key("w")())
	assert.Equal(t, before, m.layout())
	assert.Contains(t, flat(m), "detail: wide, seen from 150 columns")
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	assert.Equal(t, 73, m.layout().detail.w)
}

func TestAWidthThatIsNotKeptSaysWhy(t *testing.T) {
	m := wideConsole(t, 170, nil, func(DetailWidth) error { return errors.New("this user cannot write it") })
	m.Update(m.key("w")())
	assert.Contains(t, flat(m), "detail: wide for this session only: this user cannot write it")
	assert.Equal(t, DetailWide, m.detailW)

	m = wideConsole(t, 170, nil, func(DetailWidth) error { return errors.New("this user cannot write it") })
	save := m.key("w")
	m.outcome = "copied: morzer status"
	m.Update(save())
	assert.Equal(t, "copied: morzer status", m.outcome, "what was done since keeps its own")

	m = wideConsole(t, 170, nil, nil)
	assert.Nil(t, m.key("w"))
	assert.Contains(t, flat(m), "detail: wide for this session only")

	m = wideConsole(t, 170, func() (DetailWidth, error) { return "", errors.New(`it says detail "huge"`) }, nil)
	assert.Equal(t, DetailNormal, m.detailW)
	assert.Contains(t, flat(m), `can't read the saved detail width: it says detail "huge"`)
}

// As the theme's: the last choice is kept on the way out, once.
func TestTheLastWidthIsKeptWhenTheConsoleEndsBeforeItsSave(t *testing.T) {
	var kept []DetailWidth
	m := wideConsole(t, 170, nil, func(w DetailWidth) error { kept = append(kept, w); return nil })
	m.flushChoices()
	assert.Empty(t, kept, "nothing chosen, nothing written")
	save := m.key("w")
	m.flushChoices()
	assert.Nil(t, save())
	assert.Equal(t, []DetailWidth{DetailWide}, kept)
}

// A review's detail is the one with the most to read.
func TestWWorksInAReview(t *testing.T) {
	m := goldenBoards(t)["review"](t)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	require.Equal(t, sceneReview, m.scene())
	stage := m.acting.stage
	hit(m, "w")
	assert.Equal(t, DetailWide, m.detailW)
	assert.Equal(t, sceneReview, m.scene(), "the review stays")
	assert.Equal(t, stage, m.acting.stage)
}

// w is a letter wherever one is typed.
func TestWIsTypedInAFilter(t *testing.T) {
	m := wideConsole(t, 170, nil, nil)
	hit(m, "2", "/", "w")
	assert.Equal(t, DetailNormal, m.detailW)
}

// Every board fits its screen at every width, on the narrowest and a usual one.
func TestEveryBoardFitsAtEveryDetailWidth(t *testing.T) {
	for name, board := range goldenBoards(t) {
		for _, w := range DetailWidths {
			for _, width := range []int{threeWide, 170} {
				t.Run(name+" "+string(w), func(t *testing.T) {
					m := board(t)
					m.detailW = w
					m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
					assertFits(t, m)
				})
			}
		}
	}
}
