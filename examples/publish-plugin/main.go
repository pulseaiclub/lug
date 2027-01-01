// Command publish-plugin walks through the whole life of a lug plugin:
//
//	init     scaffold a plugin project (rockspec + src/ modules)
//	publish  push it to a git remote the way you would push to GitHub,
//	         with a version tag
//	consume  install it from that remote into another project's tree and
//	         require it
//
// Run with no command for the full loop in a scratch directory:
//
//	go run ./examples/publish-plugin
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pulseaiclub/lug"
)

func main() {
	log.SetFlags(0)
	flag.Parse()
	args := flag.Args()
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "init":
		cmdInit(args)
	case "publish":
		cmdPublish(args)
	case "consume":
		cmdConsume(args)
	case "":
		fullLoop()
	default:
		log.Fatalf("unknown command %q (use init, publish or consume, or none for the full loop)", cmd)
	}
}

// ---------------------------------------------------------------------------
// init
// ---------------------------------------------------------------------------

func cmdInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	dir := fs.String("dir", "", "target directory (default: ./<name>)")
	_ = fs.Parse(args)
	name := fs.Arg(0)
	if name == "" {
		log.Fatal("usage: publish-plugin init [-dir DIR] <name>  (flags go first)")
	}
	target := *dir
	if target == "" {
		target = name
	}
	if err := scaffold(name, target); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("scaffolded plugin %q at %s:\n", name, target)
	printTree(target)
	fmt.Println("\nnext: edit src/, then publish it:")
	fmt.Printf("  git -C %s init && git -C %s add -A && git -C %s commit -m v1.0.0 && git -C %s tag v1.0.0\n", target, target, target, target)
	fmt.Printf("  publish-plugin publish %s\n", target)
}

// scaffold writes a publishable plugin project: a rockspec at the root and
// the Lua modules under src/. The rockspec is what makes it installable —
// name, version, dependencies, and the module -> file mapping.
func scaffold(name, dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("%s already exists", dir)
	}
	files := map[string]string{
		"rockspec":                               fmt.Sprintf(templateRockspec, name, name, name, name),
		filepath.Join("README.md"):               fmt.Sprintf(templateReadme, name, name),
		filepath.Join("src", name, "init.lua"):   fmt.Sprintf(templateInit, name),
		filepath.Join("src", name, "config.lua"): templateConfig,
	}
	for path, content := range files {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

const templateRockspec = `package = "%[1]s"
version = "1.0.0-1"
-- Pin the interpreter your plugin is written for: "lug" is checked against
-- the running lug's version and never fetched. Add dependencies on other
-- packages here as table entries with a url (see the README).
dependencies = { "lug >= 0.1" }
build = {
	type = "builtin",
	modules = {
		["%[2]s"] = "src/%[3]s/init.lua",
		["%[4]s.config"] = "src/%[3]s/config.lua",
	},
}
`

const templateInit = `type Config = { greeting: string, punctuation: string, debug: boolean }
local config: Config = require("%[1]s.config")

local M = {}

-- Everything the plugin exposes lives on M; configuration lives in a
-- separate module so hosts can override it before loading.
M.config = config

function M.greet(who: string): string
	return config.greeting .. ", " .. who .. config.punctuation
end

return M
`

const templateConfig = `local M: { greeting: string, punctuation: string, debug: boolean } = {
	greeting = "hello",
	punctuation = "!",
	debug = false,
}

return M
`

const templateReadme = `# %[1]s

A plugin for hosts embedding lug. Install it from this repository:

	pkg.add{ url = "github:you/%[1]s", tag = "v1.0.0" }
	local plugin: { greet: (string) -> string } = require("%[1]s")
	print(plugin.greet("lug"))

Requires the git binary on the consumer side (local paths and archive
URLs work too).
`

// ---------------------------------------------------------------------------
// publish
// ---------------------------------------------------------------------------

func cmdPublish(args []string) {
	fs := flag.NewFlagSet("publish", flag.ExitOnError)
	remote := fs.String("remote", "", "git remote to push to (default: a bare repo in a scratch directory)")
	tag := fs.String("tag", "v1.0.0", "tag to publish under")
	_ = fs.Parse(args)
	dir := fs.Arg(0)
	if dir == "" {
		log.Fatal("usage: publish-plugin publish [-remote URL] [-tag v1.0.0] <dir>  (flags go first)")
	}
	if _, err := os.Stat(filepath.Join(dir, "rockspec")); err != nil {
		log.Fatalf("%s has no rockspec; a publishable plugin needs one at its root", dir)
	}
	if *remote == "" {
		scratch, err := os.MkdirTemp("", "lug-publish-remote")
		if err != nil {
			log.Fatal(err)
		}
		*remote = filepath.Join(scratch, filepath.Base(dir)+".git")
	}
	if err := publish(dir, *remote, *tag); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("published %s as %s to\n  %s\n", dir, *tag, *remote)
	fmt.Println("on GitHub this is:")
	fmt.Printf("  pkg.add{ url = \"github:you/%s\", tag = \"%s\" }\n", strings.TrimSuffix(filepath.Base(*remote), ".git"), *tag)
}

// publish simulates what GitHub hosts: a bare repository receiving the
// plugin's files plus a version tag. push to your GitHub remote instead and
// the consumer side cannot tell the difference.
func publish(dir, remote, tag string) error {
	if err := os.MkdirAll(remote, 0o755); err != nil {
		return err
	}
	if err := git(remote, "init", "--bare", "-q"); err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "lug-publish-work")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	if err := git(work, "init", "-q", "-b", "main"); err != nil {
		return err
	}
	if err := copyTree(dir, work); err != nil {
		return err
	}
	if err := git(work, "add", "-A"); err != nil {
		return err
	}
	if err := git(work, "commit", "-q", "-m", tag); err != nil {
		return err
	}
	if err := git(work, "tag", tag); err != nil {
		return err
	}
	return git(work, "push", "-q", remote, "HEAD:refs/heads/main", "--tags")
}

func git(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=lug", "GIT_AUTHOR_EMAIL=lug@example.com",
		"GIT_COMMITTER_NAME=lug", "GIT_COMMITTER_EMAIL=lug@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// ---------------------------------------------------------------------------
// consume
// ---------------------------------------------------------------------------

func cmdConsume(args []string) {
	fs := flag.NewFlagSet("consume", flag.ExitOnError)
	tag := fs.String("tag", "v1.0.0", "tag to install")
	name := fs.String("name", "", "package name (default: derived from the URL)")
	keep := fs.Bool("keep", false, "keep the install tree")
	_ = fs.Parse(args)
	url := fs.Arg(0)
	if url == "" {
		log.Fatal("usage: publish-plugin consume [-tag v1.0.0] [-name my-plugin] <url-or-path>  (flags go first)")
	}
	if *name == "" {
		base := filepath.Base(strings.TrimSuffix(url, ".git"))
		*name = strings.TrimSuffix(base, filepath.Ext(base))
	}
	tree, err := os.MkdirTemp("", "lug-consume-")
	if err != nil {
		log.Fatal(err)
	}
	if !*keep {
		defer func() { _ = os.RemoveAll(tree) }()
	}
	if err := consume(url, *tag, *name, tree); err != nil {
		log.Fatal(err)
	}
	if *keep {
		fmt.Println("install tree kept at", tree)
	}
}

// consume is the "other project": its own install tree, one pkg.add of the
// published plugin, and a require.
func consume(url, tag, name, tree string) error {
	env := lug.New()
	env.Set("plugin_url", lug.String(url))
	env.Set("plugin_tag", lug.String(tag))
	env.Set("plugin_name", lug.String(name))
	env.Set("demo_root", lug.String(tree))
	script, err := lug.Compile(consumerLua, "consumer.lua")
	if err != nil {
		return err
	}
	_, err = script.Run(env)
	return err
}

const consumerLua = `
-- Another project, needing this one plugin: one add, one require.
local root: string, name: string = demo_root, plugin_name
local source: { url: string, tag: string } = { url = plugin_url, tag = plugin_tag }
pkg.root(root)
pkg.add(source)

type Plugin = { greet: (string) -> string, config: { debug: boolean } }
local plugin: Plugin = require(name)
print("greeting: " .. plugin.greet("lug"))
print("config.debug: " .. tostring(plugin.config.debug))
for name: string, version: string in pairs(pkg.list()) do
	print("installed: " .. name .. " " .. version)
end
print("ok")
`

// ---------------------------------------------------------------------------
// the full loop
// ---------------------------------------------------------------------------

// fullLoop scaffolds, publishes and consumes in one scratch directory, the
// way you would spread across GitHub and your host project.
func fullLoop() {
	base, err := os.MkdirTemp("", "lug-plugin-demo")
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(base) }()

	dir := filepath.Join(base, "my-plugin")
	remote := filepath.Join(base, "my-plugin.git")

	fmt.Println("[1/3] init: scaffold the plugin project")
	if err := scaffold("my-plugin", dir); err != nil {
		log.Fatal(err)
	}
	printTree(dir)

	fmt.Println("\n[2/3] publish: push it to a git remote with a version tag")
	if err := publish(dir, remote, "v1.0.0"); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("pushed to %s (tag v1.0.0)\n", remote)
	fmt.Println("pushed to GitHub, the same install works with:")
	fmt.Println(`  pkg.add{ url = "github:you/my-plugin", tag = "v1.0.0" }`)

	fmt.Println("\n[3/3] consume: another project installs and requires it")
	if err := consume(remote, "v1.0.0", "my-plugin", filepath.Join(base, "consumer-tree")); err != nil {
		log.Fatal(err)
	}
}

func printTree(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		if rel == "." {
			return nil
		}
		prefix := "  "
		if d.IsDir() {
			prefix += "+ "
		} else {
			prefix += "| "
		}
		fmt.Println(prefix + filepath.ToSlash(rel))
		return nil
	})
}
