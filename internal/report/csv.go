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
			strconv.FormatBool(r.Resolver.System), string(st.State), st.Detail, strconv.FormatBool(st.Sidelined),
			num(r.Reliability()),
		}
		for _, k := range bench.Kinds {
			t := r.Timing(k)
			row = append(row,
				strconv.Itoa(t.Sent), strconv.Itoa(t.Answered), strconv.Itoa(t.Failed), strconv.Itoa(t.Lost),
				optNum(t.Min, t.N > 0), optNum(t.Mean, t.N > 0), optNum(t.Median, t.N > 0),
				optNum(t.P95, t.N > 0), optNum(t.P99, t.N > 0), optNum(t.Max, t.N > 0),
				optNum(t.StdDev, t.N > 1), optNum(t.CI95, t.N > 1))
		}
		bad, com, www, redirectTo := "", "", "", ""
		if st.Redirects.Tested {
			bad, com, www = strconv.FormatBool(st.Redirects.BadDomains), strconv.FormatBool(st.Redirects.DotCom), strconv.FormatBool(st.Redirects.WWW)
		}
		if st.Redirects.To.IsValid() {
			redirectTo = st.Redirects.To.String()
		}
		rebindBlocked, rebindTested := "", ""
		if st.Rebinding.Tested && !st.Rebinding.Unknown {
			rebindBlocked = strconv.Itoa(st.Rebinding.Blocked())
			rebindTested = strconv.Itoa(len(st.Rebinding.Results))
		}
		rejects, ad := "", ""
		if st.DNSSEC != nil {
			if !st.DNSSEC.Unknown {
				rejects = strconv.FormatBool(st.DNSSEC.RejectsBogus)
			}
			ad = strconv.FormatBool(st.DNSSEC.SetsAD)
		}
		row = append(row,
			strconv.Itoa(r.Conn.Connects), optNum(r.Conn.Handshake.Mean, r.Conn.Handshake.N > 0), r.Conn.TLSVersion, r.Conn.ALPN,
			bad, com, www, redirectTo,
			rebindBlocked, rebindTested, rejects, ad)
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }

func optNum(v float64, ok bool) string {
	if !ok {
		return ""
	}
	return num(v)
}
