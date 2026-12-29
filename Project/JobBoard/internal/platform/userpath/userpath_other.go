//go:build !windows

package userpath

func Remove(string) (bool, error) {
	return false, nil
}
