package repoinit

const (
	ClaudeProduct  = "claude"
	GenericProduct = "generic"
)

type Product struct {
	Key  string
	Name string
}

func Products() []Product {
	return []Product{
		{Key: ClaudeProduct, Name: "Claude"},
		{Key: GenericProduct, Name: "Other agents (AGENTS.md)"},
	}
}
