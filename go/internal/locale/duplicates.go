package locale

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type Variant struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Texts       []string `json:"texts"`
	Count       int      `json:"count"`
	Positions   []int    `json:"positions"` // term numbers, from 1
	indices     []int
}

// DuplicateGroup lists the different translations stored under one key of one asset.
type DuplicateGroup struct {
	File     string    `json:"file"`
	Key      string    `json:"key"`
	Variants []Variant `json:"variants"`
	// Languages names each entry of Variant.Texts.
	Languages []string `json:"languages"`
	asset     *Asset
}

type DuplicateScan struct {
	Folder string
	Groups []DuplicateGroup
	paths  []string
	assets []*Asset
}

func ScanDuplicates(ctx context.Context, folder string) (*DuplicateScan, error) {
	paths, assets, err := readFolder(ctx, folder)
	if err != nil {
		return nil, err
	}
	scan := &DuplicateScan{Folder: folder, Groups: []DuplicateGroup{}, paths: paths, assets: assets}
	for _, asset := range assets {
		byKey := map[string][]int{}
		var order []string
		for i := range asset.Terms {
			key := asset.Terms[i].Key
			if byKey[key] == nil {
				order = append(order, key)
			}
			byKey[key] = append(byKey[key], i)
		}
		for _, key := range order {
			if len(byKey[key]) < 2 {
				continue
			}
			group := DuplicateGroup{File: asset.Name(), Key: key, asset: asset}
			for _, language := range asset.Languages {
				group.Languages = append(group.Languages, language.Name+" ("+language.Code+")")
			}
			for _, i := range byKey[key] {
				term := &asset.Terms[i]
				// Compare stored text, without the Touch fallback. Type, description
				// and flags do not make a different translation.
				texts := term.rec.get("Languages").list
				at := slices.IndexFunc(group.Variants, func(v Variant) bool { return slices.Equal(v.Texts, texts) })
				if at < 0 {
					at = len(group.Variants)
					group.Variants = append(group.Variants, Variant{Type: termTypes[term.Type], Description: term.Description, Texts: texts})
				}
				group.Variants[at].indices = append(group.Variants[at].indices, i)
				group.Variants[at].Positions = append(group.Variants[at].Positions, i+1)
				group.Variants[at].Count++
			}
			scan.Groups = append(scan.Groups, group)
		}
	}
	return scan, nil
}

// Clean keeps the first record of the chosen variant. Groups with one variant need no choice.
func (s *DuplicateScan) Clean(choices map[int]int) (*Plan, error) {
	discard := map[*Asset][]int{}
	for n, group := range s.Groups {
		choice := 0
		if len(group.Variants) > 1 {
			var ok bool
			if choice, ok = choices[n]; !ok || choice < 0 || choice >= len(group.Variants) {
				return nil, fmt.Errorf("%s · %s: cần chọn bản muốn giữ lại.", group.File, group.Key)
			}
		}
		keep := group.Variants[choice].indices[0]
		for _, variant := range group.Variants {
			for _, i := range variant.indices {
				if i != keep {
					discard[group.asset] = append(discard[group.asset], i)
				}
			}
		}
	}
	if len(discard) == 0 {
		return nil, errors.New("Không có key trùng cần xóa.")
	}
	plan := &Plan{Sources: map[string][]byte{}, Selections: []Selection{{s.Folder, s.paths}}}
	for _, asset := range s.assets {
		plan.Sources[asset.Path] = asset.Original
		removed := discard[asset]
		if removed == nil {
			continue
		}
		slices.Sort(removed)
		base := asset.spans["mTerms"][0]
		var out strings.Builder
		cursor := 0
		for _, i := range removed {
			out.WriteString(asset.text[cursor : base+asset.Terms[i].rec.start])
			cursor = base + asset.Terms[i].rec.end
		}
		out.WriteString(asset.text[cursor:])
		plan.Changes = append(plan.Changes, &FileChange{Path: asset.Path, Before: asset.Original, After: asset.encode(out.String()),
			Summary: fmt.Sprintf("Xóa %d bản ghi trùng; giữ %d term.", len(removed), len(asset.Terms)-len(removed))})
	}
	return plan, nil
}
