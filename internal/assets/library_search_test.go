package assets

import "testing"

func TestRankBidirectionalAssetMatch(t *testing.T) {
	for _, tc := range []struct {
		label, query string
		summary      Summary
		aliases      []string
		want         int
	}{
		{label: "one ideograph", query: "海", summary: Summary{Name: "海边"}, want: 6},
		{label: "exact name", query: "海边", summary: Summary{Name: "海边"}, want: 8},
		{label: "forward prefix", query: "海边", summary: Summary{Name: "海边沙滩"}, want: 6},
		{label: "forward interior", query: "海边", summary: Summary{Name: "美丽的海边"}, want: 4},
		{label: "reverse prefix", query: "海边沙滩", summary: Summary{Name: "海边"}, want: 2},
		{label: "reverse interior", query: "美丽的海边", summary: Summary{Name: "海边"}, want: 2},
		{label: "reverse single glyph metadata", query: "海边", summary: Summary{Name: "海"}, want: 2},
		{label: "unrelated", query: "森林", summary: Summary{Name: "海边"}},
		{label: "arbitrary overlap does not count", query: "海边沙滩", summary: Summary{Name: "海边夕阳"}},
		{label: "normalized English reverse", query: " ＳＡＮＤＹ beach ", summary: Summary{Name: " ＢｅＡｃＨ "}, want: 2},
		{label: "alias exact", query: "beach", aliases: []string{" ＢｅＡｃＨ "}, want: 8},
		{label: "alias reverse", query: "côte rocheuse", aliases: []string{"CO\u0302TE"}, want: 2},
		{label: "category reverse", query: "sandy beach", summary: Summary{Category: "beach"}, want: 2},
		{label: "style reverse", query: "flat ink", summary: Summary{Style: "Ink"}, want: 2},
		{label: "tag reverse", query: "sandy beach", summary: Summary{Tags: []string{"beach"}}, want: 2},
		{label: "forward facet outweighs reverse name", query: "sandy beach", summary: Summary{Name: "beach", Tags: []string{"quiet sandy beach"}}, want: 3},
		{label: "max not sum", query: "sandy beach", summary: Summary{Name: "beach", Category: "beach", Style: "sand", Tags: []string{"sandy"}}, aliases: []string{"beach"}, want: 2},
		{label: "forward name outweighs reverse facet", query: "sandy beach", summary: Summary{Name: "quiet sandy beach", Category: "beach"}, want: 4},
		{label: "catalog ID exact", query: "bookshop_v1", summary: Summary{CatalogID: "bookshop_v1"}, want: 8},
		{label: "catalog ID prefix", query: "bookshop", summary: Summary{CatalogID: "bookshop_v1"}, want: 6},
		{label: "catalog ID interior", query: "shop_v1", summary: Summary{CatalogID: "bookshop_v1"}, want: 4},
		{label: "no reverse catalog ID", query: "quiet bookshop_v1", summary: Summary{CatalogID: "bookshop_v1"}},
		{label: "description forward", query: "sandy beach", summary: Summary{Description: "Photo of a sandy beach at dawn"}, want: 1},
		{label: "no reverse description", query: "sandy beach", summary: Summary{Description: "beach"}},
		{label: "reverse outweighs description only", query: "sandy beach", summary: Summary{Name: "beach", Description: "Photo of a sandy beach"}, want: 2},
		{label: "no empty field wildcard", query: "forest", summary: Summary{Name: "", Category: " ", Style: "\t", Tags: []string{""}}, aliases: []string{"　"}},
		{label: "empty query browse", query: "　", summary: Summary{Name: "海边", Category: "nature"}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			rec := libraryRecord{Detail: Detail{Summary: tc.summary}, Aliases: tc.aliases}
			if got := rank(rec, normalized(tc.query)); got != tc.want {
				t.Fatalf("rank = %d, want %d", got, tc.want)
			}
		})
	}
}
