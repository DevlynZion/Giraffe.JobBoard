// Package names checks account names and computes their skeletons. ValidName accepts 1 to 64
// characters after NFC normalisation: letters, digits, '-', '_', '.' and '@', plus combining marks
// after the first character, starting with a letter or digit; invisible characters (format
// characters, variation selectors and other default-ignorable code points such as the Hangul
// fillers) are rejected. Skeleton reduces a name to the form stored in account.name_skeleton, so
// that two names which look alike share one skeleton and the second is rejected: NFKC
// normalisation, removal of combining marks and invisible characters, the confusables table in
// confusables.txt (a curated subset of Unicode TR39 confusables.txt covering Latin, Cyrillic and
// Greek look-alikes, 0/o, 1/I/l and rn/m), case folding, then the table once more for characters
// that folding produced. Because folding makes I equal to i and the table makes I equal to l, i, I,
// l and 1 all share the skeleton letter l.
package names
