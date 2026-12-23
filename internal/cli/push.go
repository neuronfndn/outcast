package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

func (p *program) push(ctx context.Context, args []string) error {
	fs := p.flags("push", "push [options] [-- options for git push]", "Pushes the current branch and opens a push request for it. If there is one\nalready, the push updates it.")
	title := fs.String("title", "", "title (default: from your commit, or the name of the branch)")
	about := fs.String("description", "", "description, in Markdown")
	into := fs.String("into", "", "branch that it should go into (default: main)")
	repo := fs.String("repo", "", "repo that it goes to, as owner/name (default: for a fork, the one it came from)")
	stack := fs.Bool("stack", false, "open one push request for each commit")
	remote := fs.String("remote", "", "remote to push to (default: the one Git would use)")
	plain, rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(plain) > 0 {
		fs.Usage()
		return quiet(2)
	}
	if strings.ContainsAny(*title+*into+*repo, "\r\n") {
		return errors.New("only the description can have more than one line")
	}
	if *stack && (*title != "" || *about != "") {
		return errors.New("a stack takes its titles and descriptions from your commits")
	}
	if _, err := git(ctx, "rev-parse", "--git-dir"); err != nil {
		return errors.New("this folder is not in a Git repo")
	}
	branch, err := git(ctx, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return errors.New("you are not on a branch. Make one with: git switch -c <name>")
	}
	if *remote == "" {
		*remote = pushRemote(ctx, branch)
	}
	main, err := git(ctx, "symbolic-ref", "--short", "-q", "refs/remotes/"+*remote+"/HEAD")
	if err == nil {
		main = strings.TrimPrefix(main, *remote+"/")
	}
	if branch == *into || branch == main || main == "" && slices.Contains([]string{"main", "master", "trunk"}, branch) {
		return fmt.Errorf("you are on %s, which push requests go into. Take your commits to a new branch with: git switch -c <name>", branch)
	}
	opts := []string{"push-request"}
	add := func(key, v string) {
		if v != "" {
			opts = append(opts, key+"="+v)
		}
	}
	add("title", *title)
	add("into", *into)
	add("repo", *repo)
	if *stack {
		opts = append(opts, "stack")
	}
	if *about != "" {
		for line := range strings.SplitSeq(strings.ReplaceAll(*about, "\r\n", "\n"), "\n") {
			opts = append(opts, "description="+line) // one option cannot hold a line break
		}
	}
	cmd := []string{"push", "--set-upstream"}
	for _, o := range opts {
		cmd = append(cmd, "--push-option="+o)
	}
	cmd = append(append(cmd, rest...), "--", *remote, "refs/heads/"+branch+":refs/heads/"+branch)
	run := exec.CommandContext(ctx, "git", cmd...)
	run.Stdin, run.Stdout, run.Stderr = p.in, p.out, p.err
	err = run.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return quiet(max(ee.ExitCode(), 1)) // Git said why
	}
	return err
}

// pushRemote is the remote that git push would choose.
func pushRemote(ctx context.Context, branch string) string {
	for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
		if v, err := git(ctx, "config", key); err == nil && v != "" && v != "." {
			return v
		}
	}
	return "origin"
}
