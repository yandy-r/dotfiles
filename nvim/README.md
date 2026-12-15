# 💤 LazyVim

A starter template for [LazyVim](https://github.com/LazyVim/LazyVim).
Refer to the [documentation](https://lazyvim.github.io/installation) to get started.

## Plugin versions

`lazy-lock.json` pins every plugin to a commit, so all hosts run the same versions.

### Update plugins

Run `:Lazy update`, check that Neovim still works, then commit the lockfile:

```bash
git add nvim/lazy-lock.json
git commit -m "chore(nvim): update plugins"
```

### Set up a new host

The first start installs the plugins, but it also rewrites the lockfile: lazy.nvim saves it before
LazyVim's own plugin list is loaded, so those plugins lose their pins and install at their latest
commit. Put the committed lockfile back, then restore from it in a new Neovim session:

1. Start `nvim`, wait for the installs to finish, and quit.
2. Run `git restore nvim/lazy-lock.json` from the repo root.
3. Start `nvim` again and run `:Lazy restore`.

### Pick up an update from another host

After `git pull`, run `:Lazy restore`. If the pull stops because `nvim/lazy-lock.json` has local
changes, commit them or drop them with `git restore nvim/lazy-lock.json` first.
