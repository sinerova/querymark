package report

import (
	"encoding/csv"
	"io"
	"strconv"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/bench"
)

// CSV writes one row per resolver, ranked resolvers first, with every
// statistic. Times are in milliseconds.
func CSV(w io.Writer, res *bench.Result) error {
	cw := csv.NewWriter(w)
	header := []string{
		"rank", "name", "spec", "protocol", "address", "system", "state", "detail", "sidelined",
		"reliability",
	}
	for _, k := range bench.Kinds {
		p := k.String() + "_"
		header = append(header,
			p+"sent", p+"answered", p+"failed", p+"lost",
			p+"min", p+"mean", p+"median", p+"p95", p+"p99", p+"max", p+"stddev", p+"ci95")
	}
	header = append(header,
		"connects", "handshake_mean", "tls_version", "alpn",
		"redirects_bad", "redirects_com", "redirects_www", "redirect_to",
		"rebinding_blocked", "rebinding_tested", "dnssec_rejects_bogus", "dnssec_sets_ad")
	if err := cw.Write(header); err != nil {
		return err
	}

	ranking := analysis.Rank(res)
	order := append([]int(nil), ranking...)
	rankOf := make(map[int]int)
	for r, i := range ranking {
		rankOf[i] = r + 1
	}
	for i := range res.Results {
		if _, ok := rankOf[i]; !ok {
			order = append(order, i)
		}
	}
	for _, i := range order {
		r := &res.Results[i]
		st := r.Status
		rank := ""
		if n, ok := rankOf[i]; ok {
			rank = strconv.Itoa(n)
		}
		addr := ""
		if a := r.Resolver.Addr(); a.IsValid() {
			addr = a.String()
		}
		row := []string{
			rank, r.Resolver.Name, r.Resolver.Spec(), string(r.Resolver.Protocol), addr,
			boolean(r.Resolver.System), string(st.State), st.Detail, boolean(st.Sidelined),
			num(r.Reliability()),
		}
		for _, k := range bench.Kinds {
			t := r.Timing(k)
			row = append(row,
				strconv.Itoa(t.Sent), strconv.Itoa(t.Answered), strconv.Itoa(t.Failed), strconv.Itoa(t.Lost),
				num(t.Min), num(t.Mean), num(t.Median), num(t.P95), num(t.P99), num(t.Max), num(t.StdDev), num(t.CI95))
		}
		redirectTo := ""
		if st.Redirects.To.IsValid() {
			redirectTo = st.Redirects.To.String()
		}
		rebindTested := ""
		if st.Rebinding.Tested && !st.Rebinding.Unknown {
			rebindTested = strconv.Itoa(len(st.Rebinding.Results))
		}
		rejects, ad := "", ""
		if st.DNSSEC != nil {
			rejects, ad = boolean(st.DNSSEC.RejectsBogus), boolean(st.DNSSEC.SetsAD)
		}
		row = append(row,
			strconv.Itoa(r.Conn.Connects), num(r.Conn.Handshake.Mean), r.Conn.TLSVersion, r.Conn.ALPN,
			boolean(st.Redirects.BadDomains), boolean(st.Redirects.DotCom), boolean(st.Redirects.WWW), redirectTo,
			strconv.Itoa(st.Rebinding.Blocked()), rebindTested, rejects, ad)
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }

func boolean(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
