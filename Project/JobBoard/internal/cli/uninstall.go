package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/update"
)

const flagPurgeInstances = "purge-instances"

var (
	instanceFiles = []string{instance.FileName, instance.LockFileName, store.TaskFileName}

	userConfigFiles = []string{
		client.InstancesFileName, client.InstancesFileName + ".lock", client.InstancesFileName + ".*.tmp",
		noticeFile, noticeFile + ".lock", updateCheckFile, updateCheckFile + ".lock", clientConfigFile,
		workStateFile, workStateFile + ".lock", workStateFile + ".tmp",
		"credentials.json", "credentials.json.lock", ".credentials-*.json",
	}
)

type uninstallData struct {
	Program            string   `json:"program"`
	ProgramLeft        string   `json:"program_left,omitempty"`
	LinksRemoved       []string `json:"links_removed,omitempty"`
	PathRemoved        string   `json:"path_removed,omitempty"`
	ConfigDir          string   `json:"config_dir"`
	ConfigRemoved      bool     `json:"config_removed"`
	CredentialsRemoved int      `json:"credentials_removed"`
	InstancesDeleted   []string `json:"instances_deleted"`
	InstancesKept      []string `json:"instances_kept"`
}

func newUninstallCommand(a *app) *cobra.Command {
	var yes, purge bool
	cmd := withoutUpdateCheck(&cobra.Command{
		Use:   "uninstall",
		Short: "Remove jobboard from this machine; the data of your instances stays",
		Long: "Remove this program, and the login items that start your Solo instances. On Windows its folder is also\n" +
			"taken out of your PATH. Your settings and stored credentials on this machine are removed too once you\n" +
			"confirm; without a terminal they stay unless you pass --yes. Credentials are not revoked on their\n" +
			"instances.\n\n" +
			"The data of your Solo instances stays unless you pass --" + flagPurgeInstances + ", which deletes their boards, tickets\n" +
			"and backups for good. Repositories are never changed: run jobboard repo remove in them first.\n" +
			"The command is refused while a Solo instance is running.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseBoard(cmd, notByProgram); err != nil {
				return err
			}
			return a.uninstall(cmd, yes, purge)
		},
	})
	cmd.Flags().BoolVar(&yes, "yes", false, "answer yes to every question")
	cmd.Flags().BoolVar(&purge, flagPurgeInstances, false, "also delete the Solo instances of this user, with all their data and backups")
	return cmd
}

func (a *app) uninstall(cmd *cobra.Command, yes, purge bool) (err error) {
	program, err := a.programFile()
	if err != nil {
		return err
	}
	config, err := paths.ConfigDir()
	if err != nil {
		return err
	}
	solos, err := soloInstances()
	if err != nil {
		return err
	}
	if err := checkRemovable(solos, purge); err != nil {
		return err
	}
	in := bufio.NewReader(cmd.InOrStdin())
	if purge && len(solos) > 0 {
		if err := a.confirmPurge(in, solos, yes); err != nil {
			return err
		}
	}
	forget := yes || a.interactive() && a.ask(in, "Also remove your settings in "+config+" and the credentials jobboard stored for you?")
	var stored credentialsHere
	if forget {
		if stored, err = a.storedCredentials(); err != nil {
			return err
		}
	}

	data := uninstallData{Program: program, ConfigDir: config, InstancesDeleted: []string{}, InstancesKept: []string{}}
	defer func() {
		if err != nil && len(data.InstancesDeleted) > 0 {
			err = fmt.Errorf("%w; these instances are deleted already: %s", err, strings.Join(data.InstancesDeleted, ", "))
		}
	}()
	if err := a.removeLoginItems(cmd.Context(), solos); err != nil {
		return err
	}
	for _, solo := range solos {
		if !purge {
			data.InstancesKept = append(data.InstancesKept, solo.dir)
			continue
		}
		if err := purgeInstance(solo); err != nil {
			return err
		}
		data.InstancesDeleted = append(data.InstancesDeleted, solo.dir)
	}
	if forget {
		if err := a.forgetUser(config, stored); err != nil {
			return err
		}
		data.ConfigRemoved, data.CredentialsRemoved = true, len(stored.keys)
	}
	links := a.linksTo(program)
	update.CleanUp(program)
	if data.ProgramLeft, err = update.Remove(program); err != nil {
		return fmt.Errorf("remove the program: %w", err)
	}
	for _, link := range links {
		if err := os.Remove(link); err != nil {
			a.out.Warning("the link to the program is still there: " + err.Error())
			continue
		}
		data.LinksRemoved = append(data.LinksRemoved, link)
	}
	data.PathRemoved = a.removeProgramFolder(program)
	return a.out.Message(data.text(), data)
}

func (a *app) linksTo(program string) []string {
	started, startedErr := a.program()
	installed, installedErr := paths.ProgramPath()
	var links []string
	for path, err := range map[string]error{started: startedErr, installed: installedErr} {
		if err != nil {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if target, err := filepath.EvalSymlinks(path); err == nil && target == program {
			links = append(links, path)
		}
	}
	return links
}

func soloInstances() ([]soloInstance, error) {
	root, err := paths.SoloInstancesDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []soloInstance
	for _, entry := range entries {
		solo, err := findSolo(entry.Name())
		if err == nil && slices.ContainsFunc(instanceFiles, func(name string) bool { return fileExists(filepath.Join(solo.dir, name)) }) {
			found = append(found, solo)
		}
	}
	return found, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func checkRemovable(solos []soloInstance, purge bool) error {
	for _, solo := range solos {
		used, err := instance.InUse(solo.dir)
		if err != nil {
			return err
		}
		if used {
			return &client.Error{Code: contract.Conflict, Message: fmt.Sprintf(
				"nothing changed: the instance %q is running; stop it first with: jobboard instance stop --name %s", solo.name, solo.name)}
		}
		if !purge {
			continue
		}
		info, err := os.Lstat(solo.dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return &client.Error{Code: contract.Conflict, Message: "nothing changed: " + solo.dir + " is a link to a folder elsewhere; delete that instance yourself"}
		}
	}
	return nil
}

func (a *app) confirmPurge(in *bufio.Reader, solos []soloInstance, yes bool) error {
	if yes {
		return nil
	}
	if !a.interactive() {
		return invalidInput("yes", "nothing changed: confirm in a terminal that the instances are deleted, or pass --yes")
	}
	lines := []string{"These instances will be deleted for good, with all their boards, tickets and backups:"}
	for _, solo := range solos {
		lines = append(lines, "  "+solo.dir)
	}
	a.out.Prompt(strings.Join(lines, "\n") + "\n")
	if !a.ask(in, "Delete them?") {
		return errors.New("nothing changed: deleting the instances was not confirmed")
	}
	return nil
}

type credentialsHere struct {
	store  credstore.Store
	keys   []string
	shared bool
}

func (a *app) storedCredentials() (credentialsHere, error) {
	creds, err := a.credentials()
	if err != nil {
		return credentialsHere{}, err
	}
	keys, err := creds.Keys(credstore.Service)
	if err != nil {
		return credentialsHere{}, identity.NotResolved("nothing changed: the credential store cannot be read", err)
	}
	if os.Getenv(paths.HomeEnv) == "" {
		return credentialsHere{store: creds, keys: keys}, nil
	}
	instances, err := client.OpenInstanceStore()
	if err != nil {
		return credentialsHere{}, err
	}
	known, err := instances.List()
	if err != nil {
		return credentialsHere{}, err
	}
	total := len(keys)
	keys = slices.DeleteFunc(keys, func(key string) bool {
		return !slices.ContainsFunc(known, func(i client.Instance) bool { return strings.HasPrefix(key, credstore.InstanceKeys(i.UID)) })
	})
	return credentialsHere{store: creds, keys: keys, shared: len(keys) < total}, nil
}

func (a *app) removeLoginItems(ctx context.Context, solos []soloInstance) error {
	if len(solos) == 0 {
		return nil
	}
	manager, err := a.loginItems()
	if err != nil {
		return err
	}
	for _, solo := range solos {
		if err := a.disableSolo(ctx, solo, manager); err != nil {
			return err
		}
	}
	return nil
}

func purgeInstance(solo soloInstance) error {
	used, err := instance.InUse(solo.dir)
	if err == nil && used {
		err = instance.ErrRunning
	}
	if err == nil {
		err = os.RemoveAll(solo.dir)
	}
	if err != nil {
		return fmt.Errorf("delete the instance %q: %w", solo.name, err)
	}
	_ = os.Remove(filepath.Dir(solo.dir))
	return nil
}

func (a *app) forgetUser(config string, stored credentialsHere) error {
	if err := os.RemoveAll(filepath.Join(config, helper.SessionsFolder)); err != nil {
		return fmt.Errorf("remove your settings (is an agent still working?): %w", err)
	}
	for _, key := range stored.keys {
		if err := stored.store.Delete(credstore.Service, key); err != nil && !errors.Is(err, credstore.ErrNotFound) {
			return identity.NotResolved("a credential cannot be deleted from the credential store", err)
		}
	}
	if len(stored.keys) > 0 {
		a.out.Warning("the stored credentials were deleted here but not revoked; they stay valid on their instances until they are revoked or expire")
	}
	if stored.shared {
		a.out.Notice("other credentials of jobboard stay in the credential store, because another installation may use them (" + paths.HomeEnv + " is set)")
	}
	entries, err := os.ReadDir(config)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !isUserConfig(entry.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(config, entry.Name())); err != nil {
			return fmt.Errorf("remove your settings: %w", err)
		}
	}
	_ = os.Remove(config)
	return nil
}

func isUserConfig(name string) bool {
	return slices.ContainsFunc(userConfigFiles, func(pattern string) bool {
		matched, _ := filepath.Match(pattern, name)
		return matched
	})
}

func (a *app) removeProgramFolder(program string) (unlisted string) {
	installed, err := paths.ProgramPath()
	if err != nil || runtime.GOOS != "windows" {
		return ""
	}
	folder := filepath.Dir(installed)
	if resolved, err := filepath.EvalSymlinks(folder); err != nil || !strings.EqualFold(filepath.Dir(program), resolved) {
		return ""
	}
	_ = os.Remove(folder)
	removed, err := a.leavePath(folder)
	if err != nil {
		a.out.Warning(folder + " is still in your PATH: " + err.Error())
	}
	if !removed {
		return ""
	}
	return folder
}

func (d uninstallData) text() string {
	lines := []string{"Removed jobboard from " + d.Program}
	if d.ProgramLeft != "" {
		lines = append(lines, "Windows keeps the file of a running program: it is "+d.ProgramLeft+" now, and you can delete it")
	}
	if len(d.LinksRemoved) > 0 {
		lines = append(lines, "Removed the links to it: "+strings.Join(d.LinksRemoved, ", "))
	}
	if d.PathRemoved != "" {
		lines = append(lines, "Removed "+d.PathRemoved+" from your PATH")
	}
	if d.ConfigRemoved {
		lines = append(lines, fmt.Sprintf("Removed your settings in %s and your stored credentials (%d)", d.ConfigDir, d.CredentialsRemoved))
	} else {
		lines = append(lines, "Kept your settings in "+d.ConfigDir+" and your stored credentials")
	}
	if len(d.InstancesDeleted) > 0 {
		lines = append(lines, "Deleted the instances: "+strings.Join(d.InstancesDeleted, ", "))
	}
	if len(d.InstancesKept) > 0 {
		lines = append(lines, "Kept the data of your instances: "+strings.Join(d.InstancesKept, ", "))
	}
	return strings.Join(lines, "\n")
}
