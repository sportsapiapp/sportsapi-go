package sportsapi

// MergePatch merges a WebSocket delta's changes (a partial Fixture) into a fixture held as
// decoded JSON, in place: objects merge key by key, recursively; arrays and scalars replace;
// null inside a periods, tieBreaks or innings map deletes that key (removed upstream), null anywhere
// else sets null (clock: null = the match finished).
func MergePatch(dst, patch map[string]any) { mergePatch(dst, patch, "") }

func mergePatch(dst, patch map[string]any, parent string) {
	for k, v := range patch {
		if v == nil {
			if parent == "periods" || parent == "tieBreaks" || parent == "innings" {
				delete(dst, k)
			} else {
				dst[k] = nil
			}
			continue
		}
		if pm, ok := v.(map[string]any); ok {
			dm, ok := dst[k].(map[string]any)
			if !ok {
				dm = map[string]any{}
				dst[k] = dm
			}
			mergePatch(dm, pm, k)
			continue
		}
		dst[k] = v
	}
}

// MergeOdds applies an odds frame (channel odds:{id}) to an Odds held as decoded JSON, in place: a
// market in markets replaces the held market with the same key (in place) or is appended; a key in
// removed is deleted; updatedAt becomes the frame's.
func MergeOdds(held map[string]any, updatedAt any, markets []any, removed []string) {
	incoming := map[string]any{}
	order := []string{}
	for _, m := range markets {
		if mm, ok := m.(map[string]any); ok {
			if k, ok := mm["key"].(string); ok {
				if _, seen := incoming[k]; !seen {
					order = append(order, k)
				}
				incoming[k] = mm
			}
		}
	}
	gone := map[string]bool{}
	for _, k := range removed {
		gone[k] = true
	}
	cur, _ := held["markets"].([]any)
	out := make([]any, 0, len(cur)+len(incoming))
	for _, m := range cur {
		mm, _ := m.(map[string]any)
		k, _ := mm["key"].(string)
		if gone[k] {
			continue
		}
		if next, ok := incoming[k]; ok {
			out = append(out, next)
			delete(incoming, k)
			continue
		}
		out = append(out, m)
	}
	for _, k := range order {
		if m, ok := incoming[k]; ok {
			out = append(out, m)
		}
	}
	held["markets"] = out
	held["updatedAt"] = updatedAt
}

// MergeTracking applies a frame of a tracking:{id} channel (decoded JSON) to a TrackingSnapshot held as
// decoded JSON, in place: a ball frame appends its "frame" to "ball"; a trackedEvent replaces the held
// event with the same "key" (in place) or is appended; a timelineEvent (since 2026-11-13) does the same in
// "timeline" for op "upsert" and deletes the event with that "key" for op "remove"; a trackingStatus sets
// "final" / "complete" of "tracking" (nothing while it is null); a scoutSpots frame (since 2026-12-12, ice
// hockey) replaces "spots"; a rallyEvent frame (since 2026-12-12, table tennis) upserts or deletes by
// "key" in "rally" like a timelineEvent. Other frames change nothing.
func MergeTracking(held map[string]any, frame map[string]any) {
	switch frame["type"] {
	case "ball":
		if f, ok := frame["frame"].(map[string]any); ok {
			ball, _ := held["ball"].([]any)
			held["ball"] = append(ball, f)
		}
	case "trackedEvent":
		if ev, ok := frame["event"].(map[string]any); ok {
			upsertByKey(held, "events", ev)
		}
	case "timelineEvent":
		// A snapshot from a server before 2026-11-13 has no timeline: nothing to remove.
		applyByKey(held, "timeline", frame)
	case "rallyEvent":
		// Table tennis's rally events (since 2026-12-12); a snapshot without "rally" starts one.
		applyByKey(held, "rally", frame)
	case "scoutSpots":
		// Ice hockey's newest scout spot set (since 2026-12-12) replaces the held one.
		if spots, ok := frame["spots"].(map[string]any); ok {
			held["spots"] = spots
		}
	case "trackingStatus":
		if summary, ok := held["tracking"].(map[string]any); ok {
			if v, ok := frame["final"].(bool); ok {
				summary["final"] = v
			}
			if v, ok := frame["complete"].(bool); ok {
				summary["complete"] = v
			}
		}
	}
}

// applyByKey applies an op "upsert" / "remove" frame to held[list]: the event replaces the one with its key or is
// appended; a remove drops the entry with the frame's "key".
func applyByKey(held map[string]any, list string, frame map[string]any) {
	if frame["op"] == "remove" {
		items, _ := held[list].([]any)
		kept := make([]any, 0, len(items))
		for _, e := range items {
			if em, ok := e.(map[string]any); ok && em["key"] == frame["key"] {
				continue
			}
			kept = append(kept, e)
		}
		held[list] = kept
	} else if ev, ok := frame["event"].(map[string]any); ok {
		upsertByKey(held, list, ev)
	}
}

// upsertByKey replaces the entry of held[list] with item's "key" (in place), or appends item.
func upsertByKey(held map[string]any, list string, item map[string]any) {
	items, _ := held[list].([]any)
	for i, e := range items {
		if em, ok := e.(map[string]any); ok && em["key"] == item["key"] {
			items[i] = item
			return
		}
	}
	held[list] = append(items, item)
}
