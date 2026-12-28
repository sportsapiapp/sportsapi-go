package cli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	sportsapi "github.com/sportsapiapp/sportsapi-go/v2"
)

// ownFlags are the CLI's flag names; a parameter named like one gets a param- prefix.
var ownFlags = []string{"api-key", "base-url", "output", "fields", "raw", "timeout", "max-retries", "all", "max-pages", "help", "version"}

// kebab turns an API name into a command or flag name (topPlayers → top-players).
func kebab(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('-')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func flagName(p sportsapi.Param) string {
	n := kebab(p.Name)
	if slices.Contains(ownFlags, n) {
		return "param-" + n
	}
	return n
}

// operationCommands returns one command per tag, each with one subcommand per operation.
func (a *App) operationCommands() []*cobra.Command {
	var tags []*cobra.Command
	byTag := map[string]*cobra.Command{}
	for _, op := range sportsapi.Operations {
		tc := byTag[op.Tag]
		if tc == nil {
			tc = &cobra.Command{Use: kebab(op.Tag), Short: "The " + op.Tag + " operations" + endedNote(op.Summary)}
			byTag[op.Tag] = tc
			tags = append(tags, tc)
		}
		tc.AddCommand(a.operationCommand(op))
	}
	return tags
}

// positional returns the parameters given as arguments: the path ones, or, for an operation
// without any, its one required query parameter (sportsapi search query messi).
func positional(op sportsapi.Operation) []sportsapi.Param {
	var path, required []sportsapi.Param
	for _, p := range op.Params {
		switch {
		case p.In == "path":
			path = append(path, p)
		case p.Required:
			required = append(required, p)
		}
	}
	if len(path) > 0 {
		return path
	}
	if len(required) == 1 && op.Method == "GET" {
		return required
	}
	return nil
}

func (a *App) operationCommand(op sportsapi.Operation) *cobra.Command {
	pos := positional(op)
	use := kebab(op.Action)
	for _, p := range pos {
		use += " <" + kebab(p.Name) + ">"
	}
	long := op.Summary + "\n\n" + op.Method + " " + op.Path + "  (" + op.ID + ")"
	if len(op.Plans) > 0 {
		long += "\nPlans: " + strings.Join(op.Plans, ", ")
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: firstSentence(op.Summary) + endedNote(op.Summary),
		Long:  long,
		Args:  cobra.ExactArgs(len(pos)),
	}
	values := map[string]*string{}
	for _, p := range op.Params {
		if slices.ContainsFunc(pos, func(q sportsapi.Param) bool { return q.Name == p.Name }) {
			continue
		}
		usage := p.Description
		if len(p.Enum) > 0 {
			usage += " (" + strings.Join(p.Enum, "|") + ")"
		}
		if p.Required {
			usage += " [required]"
		}
		if p.Default != "" {
			usage += " [API default " + p.Default + "]"
		}
		v := new(string)
		values[p.Name] = v
		cmd.Flags().StringVar(v, flagName(p), "", usage)
	}
	var all bool
	var maxPages int
	if op.Paged {
		cmd.Flags().BoolVar(&all, "all", false, "fetch every page (from --page) and print the rows of all of them")
		cmd.Flags().IntVar(&maxPages, "max-pages", 0, "with --all: stop after this many pages (0 = no limit)")
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		params := map[string]string{}
		for i, p := range pos {
			params[p.Name] = args[i]
		}
		for _, p := range op.Params {
			v, ok := values[p.Name]
			if !ok || !cmd.Flags().Changed(flagName(p)) {
				continue
			}
			params[p.Name] = *v
		}
		for _, p := range op.Params {
			if _, ok := params[p.Name]; !ok && p.Required {
				return usageErrorf("--%s is required", flagName(p))
			}
			if v, ok := params[p.Name]; ok && len(p.Enum) > 0 && !slices.Contains(p.Enum, v) {
				return usageErrorf("--%s must be one of %s", flagName(p), strings.Join(p.Enum, ", "))
			}
		}
		out, err := a.newPrinter()
		if err != nil {
			return err
		}
		client, err := a.client()
		if err != nil {
			return err
		}
		if !all {
			res, err := client.Call(cmd.Context(), op, params)
			if err != nil {
				return err
			}
			return out.answer(res.Body)
		}
		var rows []any
		for n := 0; maxPages == 0 || n < maxPages; n++ {
			res, err := client.Call(cmd.Context(), op, params)
			if err != nil {
				return err
			}
			if a.flags.raw {
				if err := out.line(res.Body); err != nil {
					return err
				}
			} else {
				rows = append(rows, dataRows(res.Body)...)
			}
			if !nextPage(op, params, res.Body) {
				// A list cut at the last page the API serves is not the whole list; stdout stays rows only.
				if hint := truncatedHint(res.Body); hint != "" {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+hint)
				}
				break
			}
		}
		if a.flags.raw {
			return nil
		}
		return out.rows(rows)
	}
	return cmd
}

// truncatedHint is the meta.hint of an answer that ends a list at a limit of the API (meta.truncated), else "".
func truncatedHint(body []byte) string {
	var env struct {
		Meta struct {
			Truncated bool   `json:"truncated"`
			Hint      string `json:"hint"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &env); err != nil || !env.Meta.Truncated {
		return ""
	}
	return env.Meta.Hint
}

// nextPage points params at the page after the one body answers; false when it was the last. A meta.nextCursor is
// followed instead of a page number (the server pins what it served), and a call never carries both.
func nextPage(op sportsapi.Operation, params map[string]string, body []byte) bool {
	var env struct {
		Meta struct {
			Page        *int64  `json:"page"`
			HasNextPage bool    `json:"hasNextPage"`
			NextCursor  *string `json:"nextCursor"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &env); err != nil || !env.Meta.HasNextPage {
		return false
	}
	if _, ok := op.Param("cursor"); ok && env.Meta.NextCursor != nil && *env.Meta.NextCursor != "" {
		delete(params, "page")
		params["cursor"] = *env.Meta.NextCursor
		return true
	}
	page, _ := strconv.ParseInt(params["page"], 10, 64) // absent: the first page, 0
	if env.Meta.Page != nil {
		page = *env.Meta.Page
	}
	delete(params, "cursor")
	params["page"] = strconv.FormatInt(page+1, 10)
	return true
}

// endedOn finds the end of a product in its operations' summaries ("Premium odds ended on 27 December 2026.").
var endedOn = regexp.MustCompile(`\bended on (\d{1,2} \w+ \d{4})`)

// endedNote is what the short help of an operation whose product has ended says after its first sentence.
func endedNote(summary string) string {
	if m := endedOn.FindStringSubmatch(summary); m != nil {
		return " (ended " + m[1] + ")"
	}
	return ""
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}
