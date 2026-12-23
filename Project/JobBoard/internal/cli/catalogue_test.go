package cli

import "testing"

const (
	aiderProduct = `"key":"aider","display_name":"Aider \u001b[2JChat","detect":{"env":["AIDER"]},"source":"custom","state":"current","updated_at":"2026-12-23T10:00:00Z"`
	aiderModel   = `{"product":"aider","key":"one","display_name":"One","source":"custom","state":"retired","updated_at":"2026-12-23T10:00:00Z"}`
)

func TestCatalogueList(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers["GET catalogue/products"] = `{"data":[{` + aiderProduct + `,"models":[]}]}`
	s.answers["GET catalogue/products?include_retired=true"] = `{"data":[{` + aiderProduct + `,"models":[` + aiderModel + `]}]}`
	c.want([]string{"catalogue", "list"}, 0, "aider  custom  current  Aider Chat\n", "")
	c.want([]string{"catalogue", "list", "--retired"}, 0, "aider      custom  current  Aider Chat\naider one  custom  retired  One\n", "")
	c.want([]string{"catalogue", "list", "--retired", "--json"}, 0, `{"contract":"1","ok":true,"data":{"items":[{`+aiderProduct+`,"models":[`+aiderModel+`]}]}}`+"\n", "")
}

func TestCatalogueChanges(t *testing.T) {
	c, s := newAdminCLI(t)
	const products = "catalogue/products"
	for _, tc := range []struct {
		args               []string
		route, body, wrote string
	}{
		{[]string{"add", "aider", "--name", "Aider"}, "POST " + products, ` {"key":"aider","display_name":"Aider"}`, "Added AI product aider"},
		{[]string{"add", "aider", "--name", "Aider", "--detect-env", "A,B", "--detect-env-prefix", "C_", "--detect-process", "aider"}, "POST " + products,
			` {"key":"aider","display_name":"Aider","detect":{"env":["A","B"],"env_prefixes":["C_"],"processes":["aider"]}}`, "Added AI product aider"},
		{[]string{"edit", "aider", "--name", "Aider"}, "PATCH " + products + "/aider", ` {"display_name":"Aider"}`, "Changed AI product aider"},
		{[]string{"edit", "aider", "--detect-env", ""}, "PATCH " + products + "/aider", ` {"detect":{}}`, "Changed AI product aider"},
		{[]string{"retire", "aider"}, "POST " + products + "/aider/retire", "", "Retired AI product aider"},
		{[]string{"add", "aider", "one", "--name", "One"}, "POST " + products + "/aider/models", ` {"key":"one","display_name":"One"}`, "Added AI model one of aider"},
		{[]string{"edit", "aider", "one", "--name", "One"}, "PATCH " + products + "/aider/models/one", ` {"display_name":"One"}`, "Changed AI model one of aider"},
		{[]string{"retire", "aider", "one"}, "POST " + products + "/aider/models/one/retire", "", "Retired AI model one of aider"},
	} {
		answer := `{` + aiderProduct + `}`
		if len(tc.args) > 2 && tc.args[2] == "one" {
			answer = aiderModel
		}
		s.answers["confirmed "+tc.route] = `{"data":` + answer + `,"acted_as":"alice"}`
		c.wantConfirmed(s, append([]string{"catalogue"}, tc.args...), tc.wrote+"\nas alice\n", s.prompt(),
			tc.route+tc.body, poll, tc.route+tc.body+" [S1]")
	}
	c.want([]string{"catalogue", "edit", "aider"}, 13, "", "error: nothing to change: give --name or, for a product, a --detect flag\n")
	c.want([]string{"catalogue", "edit", "aider", "one", "--detect-process", "x"}, 13, "", "error: --detect-process is for products; a model has no detection signs\n")
	s.want(t)
}
