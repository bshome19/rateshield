# Instructions for Claude Code

## Commit identity

When you work for the repository owner, bshome19, commits must be from bshome19, not from Claude. Before the first commit in a clone, run:

```bash
git config user.name bshome19
git config user.email 57310666+bshome19@users.noreply.github.com
```

- Leave Claude co-author and session lines out of commit messages.
- If the only signing key available belongs to Claude, commit with `--no-gpg-sign`.
- Afterwards, check the author and committer with `git log -1 --format=fuller`.

If you work for anyone else, such as an outside contributor, keep their own git identity.
