package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
)

var costAdminCommands = []adminCommand{{
	name: "costs",
	help: "costs [account|shared] [--json]: what the server costs at Cloudflare's list prices",
	run: func(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
		asJSON := false
		var rest []string
		for _, a := range args {
			if a == "--json" || a == "-json" {
				asJSON = true
			} else {
				rest = append(rest, a)
			}
		}
		if len(rest) > 1 || len(rest) == 1 && strings.HasPrefix(rest[0], "-") {
			return usageErr("usage: foxsync admin costs [account|shared] [--json]")
		}
		all, err := e.API.Costs(ctx)
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			if asJSON {
				return json.NewEncoder(out).Encode(all)
			}
			printCosts(out, all)
			return nil
		}
		id := "shared"
		if rest[0] != "shared" {
			id = ""
			for _, a := range all.Accounts {
				if a.ID == rest[0] || a.Name == rest[0] {
					if id != "" {
						return fmt.Errorf("more than one account is called %q: give its id (foxsync admin costs --json)", rest[0])
					}
					id = a.ID
				}
			}
			if id == "" {
				return fmt.Errorf("there is no account %q", rest[0])
			}
		}
		one, err := e.API.CostsOf(ctx, id)
		if err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(out).Encode(one)
		}
		printCostLines(out, one)
		return nil
	},
}}

var costPeriods = []string{"month", "last30", "projected"}

// usd writes small amounts with enough digits to tell them apart.
func usd(n float64) string {
	switch {
	case n == 0:
		return "$0"
	case n < 0.0001:
		return "<$0.0001"
	case n < 0.01:
		return fmt.Sprintf("$%.2g", n)
	}
	return fmt.Sprintf("$%.2f", n)
}

func printCostsHead(out io.Writer, a api.CostAbout) {
	fmt.Fprintf(out, "Cloudflare's list prices of %s, every unit counted (no free amounts). US dollars, estimated.\nCounting since %s.\n\n",
		a.ListDate, time.UnixMilli(a.Since).UTC().Format("2006-01-02"))
}

func printCosts(out io.Writer, c *api.Costs) {
	printCostsHead(out, c.CostAbout)
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	row := func(name string, f func(period string) float64) {
		fmt.Fprint(w, name)
		for _, p := range costPeriods {
			fmt.Fprint(w, "\t"+usd(f(p)))
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, "\tThis month\tLast 30 days\tProjected month")
	row("Total", func(p string) float64 { return c.Periods[p].Total })
	row("Shared", func(p string) float64 { return c.Periods[p].Shared.Total })
	row("Average per account", func(p string) float64 { return c.Periods[p].Average })
	fmt.Fprintln(w, "\t\t\t")
	for _, a := range c.Accounts {
		row(a.Name, func(p string) float64 {
			return map[string]float64{"month": a.Month.Total, "last30": a.Last30.Total, "projected": a.Projected.Total}[p]
		})
	}
	w.Flush()
	if c.Currency != nil {
		fmt.Fprintf(out, "\nOne US dollar is %g %s: the total of the last 30 days is %.2f %s.\n", c.Currency.Rate, c.Currency.Code, c.Periods["last30"].Total*c.Currency.Rate, c.Currency.Code)
	}
	fmt.Fprintln(out, "\nLine by line: foxsync admin costs <account>, or foxsync admin costs shared.")
}

func printCostLines(out io.Writer, c *api.CostDetail) {
	printCostsHead(out, c.CostAbout)
	p := c.Periods["last30"]
	fmt.Fprintf(out, "%s, last 30 days: %s\n\n", c.Account.Name, usd(p.Total))
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "What\tHow much\tUnit of the price\tPrice\tCost\tHow known")
	for _, l := range p.Lines {
		for _, price := range c.Prices {
			if price.ID == l.ID {
				fmt.Fprintf(w, "%s\t%.6g\t%s\t$%g\t%s\t%s\n", price.Name, l.Qty, price.Unit, price.Price, usd(l.USD), price.How)
			}
		}
	}
	w.Flush()
}
