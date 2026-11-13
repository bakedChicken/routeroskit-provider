package schema

import (
	"fmt"
	"strings"
)

// Script returns a RouterOS script that walks the command tree below each root with
// /console/inspect and prints a recording (see ParseRecording for the line format). A root is
// an inspect path such as "ip,firewall" or "" for the top of the tree. With deep false only the
// roots themselves are listed, not the menus below them.
//
// The script runs read-only inspect requests only. It is one line, so it can be passed as the
// command of an SSH session or of hq's exec.
func Script(roots []string, deep bool) string {
	return script(roots, deep, func(expr string) string { return ":put " + expr })
}

// MeasureScript is Script with every :put replaced by a byte count; it prints the size the
// recording would have per top-level menu. It is used to split a large walk into calls that stay
// under an output limit.
func MeasureScript(roots []string, deep bool) string {
	s := script(roots, deep, func(expr string) string {
		return `:local top $p; :local ci [:find $p ","]; :if ([:typeof $ci]="num") do={:set top [:pick $p 0 $ci]}; :if ([:typeof ($tot->$top)]!="num") do={:set ($tot->$top) 0}; :set ($tot->$top) (($tot->$top)+[:len ` + expr + `]+1)`
	})
	return `:local tot [:toarray ""]; ` + s + `; :foreach k,v in=$tot do={:put ($k." ".$v)}`
}

func script(roots []string, deep bool, put func(string) string) string {
	var b strings.Builder
	// rows normalises an inspect result: a single row comes back as one key-value array, not a
	// list of rows, and an empty result as an empty array.
	b.WriteString(`:local rows do={:local r [/console/inspect as-value request=$req path=$p]; :if ([:typeof ($r->0)]="array") do={:return $r}; :local a [:toarray ""]; :if ([:len $r]>0) do={:set ($a->0) $r}; :return $a}; `)
	// comp lists the completions the console would offer for an argument value: enum members
	// (style none) and keywords such as yes, no and auto (style arg).
	b.WriteString(`:local comp do={:local s ""; :foreach r in=[$rows req=completion p=$p] do={:if (($r->"show") and (($r->"style")="none" or ($r->"style")="arg")) do={:set s ($s."\t".($r->"style").":".($r->"completion"))}}; :return $s}; `)
	b.WriteString(`:local q [:toarray ""]; `)
	for i, r := range roots {
		fmt.Fprintf(&b, `:set ($q->%d) "%s"; `, i, r)
	}
	fmt.Fprintf(&b, `:local deep %t; :local i 0; :local seen [:toarray ""]; `, deep)
	b.WriteString(`:while ($i<[:len $q]) do={:local p ($q->$i); :set i ($i+1); :local line ""; :local self ""; :local cmds [:toarray ""]; :local hasget false; `)
	b.WriteString(`:foreach e in=[$rows req=child p=$p] do={:local t ($e->"node-type"); :local n ($e->"name"); :if (($e->"type")="self") do={:set self $t} else={:set line ($line."\t".$n.":".$t); :local np $n; :if ($p!="") do={:set np ($p.",".$n)}; :if ($deep and ($t="dir" or $t="path")) do={:set q ($q,$np)}; :if ($t="cmd" and $p!="") do={:if ($n="add" or $n="set") do={:set cmds ($cmds,$np)}; :if ($n="get") do={:set hasget true}}}}; `)
	b.WriteString(put(`("N\t".$p."\t".$self.$line)`) + "; ")
	b.WriteString(`:if ($hasget) do={` + put(`("V\t".$p.[$comp p=($p.",get,value-name") rows=$rows])`) + `}; `)
	b.WriteString(`:foreach c in=$cmds do={:local args ""; :local al [$rows req=child p=$c]; :foreach a in=$al do={:if (($a->"type")="child") do={:set args ($args."\t".($a->"name"))}}; `)
	b.WriteString(put(`("A\t".$c.$args)`) + "; ")
	b.WriteString(`:foreach a in=$al do={:if (($a->"type")="child") do={:local ap ($c.",".($a->"name")); :local s ""; :foreach r in=[$rows req=syntax p=$ap] do={:set s ($s."\n".($r->"nested")."\t".($r->"nonorm")."\t".($r->"symbol-type")."\t".($r->"symbol")."\t".($r->"text"))}; `)
	b.WriteString(`:local k ("k".$s); :if ([:typeof ($seen->$k)]="str") do={` + put(`("R\t".$ap."\t".($seen->$k))`) + `} else={:set ($seen->$k) $ap; ` + put(`("S\t".$ap.$s)`) + `}; `)
	b.WriteString(`:local ev [$comp p=$ap rows=$rows]; :if ($ev!="") do={:local ek ("e".$ev); :if ([:typeof ($seen->$ek)]="str") do={` + put(`("F\t".$ap."\t".($seen->$ek))`) + `} else={:set ($seen->$ek) $ap; ` + put(`("E\t".$ap.$ev)`) + `}}}}}}`)
	return b.String()
}
