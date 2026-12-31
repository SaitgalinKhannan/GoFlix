package library

import (
	"slices"
	"testing"
)

func TestCleanTitle(t *testing.T) {
	tests := []struct {
		name  string
		title string
		year  int
	}{
		{"Ghost.in.the.Shell.2.2004.2160p.BDRIP.DATPHYR.mkv", "Ghost in the Shell 2", 2004},
		{"Ghost.in.the.Shell.1995.BDRemux.2160p.mkv", "Ghost in the Shell", 1995},
		{"Spider.Man.2002.OM.WEB-DL.AMZN.1080p-SOFCJ.mkv", "Spider Man", 2002},
		{"Blade.Runner.2049.2017.BluRay.1080p.mkv", "Blade Runner 2049", 2017},
		{"Wonder Woman 1984 (2020) WEB-DL.mkv", "Wonder Woman 1984", 2020},
		{"1917.2019.BDRip.avi", "1917", 2019},
		{"2012 (2009).mkv", "2012", 2009},
		{"Брат 2 (2000) BDRip [1080p].mkv", "Брат 2", 2000},
		{"[SubsPlease] Frieren - 01 (1080p).mkv", "Frieren - 01", 0},
		{"Fargo.S02.1080p.BluRay.DTS-GRP", "Fargo · сезон 2", 0},
		{"Кухня. Сезон 3 (2014) WEB-DL", "Кухня · сезон 3", 0},
		{"Кухня 3 сезон", "Кухня · сезон 3", 0},
		{"Mr. Robot 2015.mp4", "Mr. Robot", 2015},
		{"1080p.mkv", "1080p", 0},
	}
	for _, tt := range tests {
		if title, year := cleanTitle(tt.name); title != tt.title || year != tt.year {
			t.Errorf("cleanTitle(%q) = %q, %d; want %q, %d", tt.name, title, year, tt.title, tt.year)
		}
	}
}

func TestIsSeries(t *testing.T) {
	tests := []struct {
		names []string
		want  bool
	}{
		{[]string{"Show.S01E01.mkv", "Show.S01E02.mkv"}, true},
		{[]string{"show 1x01 Pilot.avi", "show 1x02 Other.avi"}, true},
		{[]string{"01 серия.mkv", "02 серия.mkv"}, true},
		{[]string{"Кухня 01.avi", "Кухня 02.avi", "Кухня 10.avi"}, true},
		{[]string{"Brat.1997.mkv", "Alien.1979.mkv"}, false},
		{[]string{"Alien.1979.mkv"}, false},
	}
	for _, tt := range tests {
		if got := isSeries(tt.names); got != tt.want {
			t.Errorf("isSeries(%q) = %v", tt.names, got)
		}
	}
}

func TestEpisodeLabel(t *testing.T) {
	for name, want := range map[string]string{
		"Show.S01E03.1080p.mkv": "Сезон 1, серия 3",
		"show 2x11 Title.avi":   "Сезон 2, серия 11",
		"07 серия.mkv":          "Серия 7",
		"Кухня 05.avi":          "Серия 5",
	} {
		if got := episodeLabel(name, 4); got != want {
			t.Errorf("episodeLabel(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestNaturalOrder(t *testing.T) {
	names := []string{"Серия 10", "серия 2", "Серия 1", "Серия 02b"}
	slices.SortFunc(names, func(a, b string) int {
		if naturalLess(a, b) {
			return -1
		}
		return 1
	})
	want := []string{"Серия 1", "серия 2", "Серия 02b", "Серия 10"}
	if !slices.Equal(names, want) {
		t.Fatalf("got %q, want %q", names, want)
	}
}
