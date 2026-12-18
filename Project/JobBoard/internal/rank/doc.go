// Package rank makes the fractional index keys stored in ticket.rank and subtask.position, so that
// moving one ticket or subtask rewrites one row only. A key is a string over the base-62 alphabet
// 0-9, A-Z, a-z, which is in ASCII order, so keys compare correctly byte by byte, as Go strings and
// as SQLite TEXT under the default BINARY collation. A key is an integer part followed by an
// optional fraction: the first character gives the integer part's length ('a' to 'z' for 2 to 27
// characters counting upwards, 'Z' to 'A' for 2 to 27 counting downwards), and the fraction never
// ends in '0'. First returns "a0". Between(a, b) returns a key strictly between a and b, where an
// empty string is an open end; adding at either end steps the integer part, so repeated appends
// or prepends grow keys only logarithmically, and only repeated inserts into the same gap lengthen
// the fraction. When a key grows past RebalanceLength characters the caller may rewrite the whole
// list with Spread(n), which returns n short, evenly spaced, increasing keys.
package rank
