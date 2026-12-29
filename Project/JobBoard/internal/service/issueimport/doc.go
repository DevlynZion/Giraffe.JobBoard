// Package issueimport imports the open GitHub Issues of a board's linked repository into its Backlog
// (Design §10.4), for humans with step-up (board.import_issues). The call without a step-up asks GitHub
// nothing. The confirmed call first checks that the linked name still belongs to the linked repository,
// then reads the open issues page by page outside any transaction. The first page is always read; before
// each further one the budget reserve is asked, and below it the reading stops and the answer is not
// complete. A failure of GitHub imports nothing. The tickets are written after the last page, in
// transactions of 25 so that a long import never holds up other writes, each with the issue's title, body
// and labels and an issue link to the original. The last transaction uses the step-up and stores the
// answer, so an import that broke off is continued by repeating the call. An issue that any ticket of the
// board already links, closed and cleared-out tickets included, is skipped, so another run adds only what
// is new. A text JobBoard has no room for is shortened, and an issue whose text looks like a credential is
// left out and named in the answer unless the call confirms such texts.
package issueimport
