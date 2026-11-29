package splitter

import (
	"fmt"
	"sort"

	"github.com/postalservice14/itemize-ynab/internal/domain/allocator"
)

// BuildOrderSplits splits all of an order's charges at once and returns one
// split list per charge, in input order.
//
// The retailer does not say which items a charge paid for, so per charge the
// categories are a choice; per order they are not. Each category's total
// across the charges is its proportional share of their sum (largest
// remainder, as in BuildSplits), and the charges are then filled from those
// totals, largest charge first and largest category first, so each charge
// spans as few categories as possible. Ties keep input order. One charge gives
// exactly what BuildSplits gives. Memos carry each item's share of its
// category's order total, so a category split over two charges shows the same
// memo on both.
//
// With byItem (see ByItem) every item is its own split instead of its
// category: same allocation and fill, items in place of categories, and the
// memo is just the item's name.
func BuildOrderSplits(chargesCents []int64, items []Item, resolve CategoryResolver, byItem bool) ([][]Split, error) {
	total, err := chargeTotal(chargesCents)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNoItems
	}
	subtotals, order, err := categorySubtotals(items)
	if err != nil {
		return nil, err
	}
	var groups []*group
	if byItem {
		groups, err = itemGroups(items, order, resolve)
	} else {
		groups, err = resolveGroups(items, subtotals, order, resolve)
	}
	if err != nil {
		return nil, err
	}
	targets, err := categoryTargets(total, groups)
	if err != nil {
		return nil, err
	}
	return fill(chargesCents, groups, targets), nil
}

func chargeTotal(chargesCents []int64) (int64, error) {
	if len(chargesCents) == 0 {
		return 0, fmt.Errorf("%w: no charges", ErrInvalidCharge)
	}
	var total int64
	for _, c := range chargesCents {
		if c <= 0 || c > (1<<63-1)/milliPerCent-total {
			return 0, fmt.Errorf("%w: %d cents", ErrInvalidCharge, c)
		}
		total += c
	}
	return total, nil
}

// categoryTargets is each group's share of total, in cents.
func categoryTargets(total int64, groups []*group) ([]int64, error) {
	weights := make([]int64, len(groups))
	var positive bool
	for i, g := range groups {
		weights[i] = g.weight
		positive = positive || g.weight > 0
	}
	if !positive {
		return nil, ErrNoPositiveSubtotal
	}
	targets, err := allocator.Allocate(total, weights)
	if err != nil {
		return nil, fmt.Errorf("splitter: allocate: %w", err)
	}
	return targets, nil
}

// fill takes each charge, largest first, from the categories with the largest
// targets first.
func fill(chargesCents []int64, groups []*group, targets []int64) [][]Split {
	chargeOrder := descending(chargesCents)
	catOrder := descending(targets)
	remaining := append([]int64(nil), targets...)
	memos := make([]string, len(groups))
	for i, g := range groups {
		memos[i] = splitMemo(g, targets[i])
	}
	out := make([][]Split, len(chargesCents))
	next := 0
	for _, ci := range chargeOrder {
		need := chargesCents[ci]
		for need > 0 {
			gi := catOrder[next]
			take := min(need, remaining[gi])
			if take > 0 {
				out[ci] = append(out[ci], Split{CategoryID: groups[gi].id, AmountMilli: -take * milliPerCent, Memo: memos[gi], item: groups[gi].item})
				remaining[gi] -= take
				need -= take
			}
			if remaining[gi] == 0 {
				next++
			}
		}
		sortSplits(out[ci])
	}
	return out
}

// descending returns the indexes of values, largest value first, ties in
// index order.
func descending(values []int64) []int {
	idx := make([]int, len(values))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return values[idx[a]] > values[idx[b]] })
	return idx
}

// MergeSplits combines split lists into one, summing amounts per category.
// By-item splits merge per item instead, so each item keeps its own line. The
// result is sorted like BuildSplits.
//
// A line made of one piece keeps its memo. A category line made of several
// pieces (a separately charged tip's share plus the items' share, say) gets
// its memo rebuilt from items, the order's categorized items, for the merged
// amount, so its item shares add up to the line. A category no item resolves
// to (a tip_category line) keeps its first piece's memo.
func MergeSplits(items []Item, resolve CategoryResolver, lists ...[]Split) []Split {
	type key struct {
		cat  string
		item int
	}
	var out []Split
	var pieces []int
	pos := map[key]int{}
	for _, list := range lists {
		for _, s := range list {
			k := key{s.CategoryID, s.item}
			if i, ok := pos[k]; ok {
				out[i].AmountMilli += s.AmountMilli
				pieces[i]++
				continue
			}
			pos[k] = len(out)
			out = append(out, s)
			pieces = append(pieces, 1)
		}
	}
	rebuildMemos(out, pieces, items, resolve)
	sortSplits(out)
	return out
}

// rebuildMemos gives each category split merged from several pieces the memo
// of its category's items for its merged amount. When the items cannot be
// grouped, the memos are left as they are.
func rebuildMemos(splits []Split, pieces []int, items []Item, resolve CategoryResolver) {
	subtotals, order, err := categorySubtotals(items)
	if err != nil {
		return
	}
	groups, err := resolveGroups(items, subtotals, order, resolve)
	if err != nil {
		return
	}
	byID := make(map[string]*group, len(groups))
	for _, g := range groups {
		byID[g.id] = g
	}
	for i := range splits {
		if pieces[i] < 2 || splits[i].item != 0 {
			continue
		}
		if g, ok := byID[splits[i].CategoryID]; ok {
			splits[i].Memo = groupMemo(g, -splits[i].AmountMilli/milliPerCent)
		}
	}
}

// sortSplits orders splits largest to smallest by absolute amount, ties by
// CategoryID.
func sortSplits(splits []Split) {
	sort.SliceStable(splits, func(a, b int) bool {
		if splits[a].AmountMilli != splits[b].AmountMilli {
			return splits[a].AmountMilli < splits[b].AmountMilli // more negative = larger
		}
		return splits[a].CategoryID < splits[b].CategoryID
	})
}
