package export

import (
	"slices"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/rank"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/catalogue"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const repositoryHost = "github.com"

var checks = map[string]func(row store.Row) error{
	"ai_product":       checkProduct,
	"ai_model":         checkModel,
	"account":          checkAccount,
	"board":            checkBoard,
	"instance_setting": func(row store.Row) error { return settings.CheckValue(false, str(row, "key"), str(row, "value")) },
	"board_setting":    func(row store.Row) error { return settings.CheckValue(true, str(row, "key"), str(row, "value")) },
	"pull_request":     checkPullRequest,
	"label":            func(row store.Row) error { return validate.LabelName(str(row, "name")) },
	"epic":             checkEpic,
	"ticket":           checkTicket,
	"subtask":          checkSubtask,
	"ticket_link":      checkLink,
	"comment":          checkComment,
}

func str(row store.Row, column string) string {
	s, _ := row[column].(string)
	return s
}

func number(row store.Row, column string) int64 {
	n, _ := row[column].(int64)
	return n
}

func first(problems ...error) error {
	for _, err := range problems {
		if err != nil {
			return err
		}
	}
	return nil
}

func ifGiven(row store.Row, column string, check func(string) error) error {
	if _, ok := row[column]; !ok {
		return nil
	}
	return check(str(row, column))
}

func branch(row store.Row, column string) error {
	return ifGiven(row, column, func(s string) error { return validate.BranchName(column, s) })
}

func position(row store.Row, column string) error {
	if err := rank.Validate(str(row, column)); err != nil {
		return refused("%s is not a valid position", column)
	}
	return nil
}

func checkProduct(row store.Row) error {
	return catalogue.CheckEntry(str(row, "product_key"), str(row, "display_name"), str(row, "detect"))
}

func checkModel(row store.Row) error {
	return catalogue.CheckEntry(str(row, "model_key"), str(row, "display_name"), "")
}

func checkAccount(row store.Row) error {
	name := str(row, "name")
	if !names.ValidName(name) {
		return refused("%q is not a valid account name", name)
	}
	return first(
		ifGiven(row, "display_name", account.CheckDisplayName),
		ifGiven(row, "disabled_reason", account.CheckReason),
	)
}

func checkBoard(row store.Row) error {
	if err := board.CheckImported(str(row, "key"), str(row, "name"), str(row, "default_branch")); err != nil {
		return err
	}
	owner, name := str(row, "repo_owner"), str(row, "repo_name")
	if owner == "" && name == "" && str(row, "repo_host") == "" {
		return nil
	}
	if host := str(row, "repo_host"); host != "" && host != repositoryHost {
		return refused("repo_host must be %s", repositoryHost)
	}
	_, _, _, err := validate.PullRequestURL("https://" + repositoryHost + "/" + owner + "/" + name + "/pull/1")
	if err != nil {
		return refused("repo_owner and repo_name do not name a repository on %s", repositoryHost)
	}
	return nil
}

func checkPullRequest(row store.Row) error {
	_, _, _, err := validate.PullRequestURL(str(row, "url"))
	return err
}

func checkEpic(row store.Row) error {
	return first(
		validate.Title(str(row, "title")),
		ifGiven(row, "colour", func(colour string) error {
			if !slices.Contains(epic.Palette[:], colour) {
				return refused("%q is not a colour of an epic", colour)
			}
			return nil
		}),
		branch(row, "branch"),
		branch(row, "base_branch"),
	)
}

func checkTicket(row store.Row) error {
	return first(
		validate.Title(str(row, "title")),
		ifGiven(row, "close_reason", validate.CloseReason),
		position(row, "rank"),
		branch(row, "branch"),
		branch(row, "base_branch"),
	)
}

func checkSubtask(row store.Row) error {
	return first(validate.SubtaskText(str(row, "text")), position(row, "position"))
}

func checkLink(row store.Row) error {
	switch value := str(row, "value"); str(row, "kind") {
	case "branch":
		return validate.BranchName("value", value)
	case "pr":
		_, _, _, err := validate.PullRequestURL(value)
		return err
	default:
		return validate.LinkURL(value)
	}
}

func checkComment(row store.Row) error {
	return ifGiven(row, "redaction_reason", validate.RedactionReason)
}
