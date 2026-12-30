# Skills

A skill is a directory with a `SKILL.md` file that gives the model
instructions for a task. deshi reads the [Agent Skills](https://agentskills.io)
format.

Project skills apply without confirmation, like [project instructions](cli.md#project-instructions).
deshi does not execute the contents of a skill. The model can follow its
instructions and run commands with your permissions.

## Create a skill

For a project skill named `proof`, create
`.agents/skills/proof/SKILL.md`. Start the file with a name and description
in YAML front matter.

```markdown
---
name: proof
description: Checks a recipe page for wrong amounts. Use before a page is published.
---

1. Weigh the flour ...
```

The first message in a chat tells the model which skills it can use.
The model can read a skill's file when the task calls for it. To include
the instructions immediately, start your prompt with `/proof`.

```sh
deshi -p "/proof the rye page" --model work/MODEL
deshi skills               # what there is for this folder, and what can't be used and why
deshi skills off proof     # turns every skill of that name off for you, in all folders
deshi skills on proof
```

The `off` and `on` commands apply to every skill with that name across all
directories. deshi saves your choices in `~/.deshi/skills.json` or
`$DESHI_HOME/skills.json`. It leaves the skill files unchanged.

## Where deshi looks

When skills share a name, the first match wins. deshi checks these
locations in order.

1. `.agents/skills` in the chat directory
2. The same directory in each parent up to the repository root
3. `~/.agents/skills`

Outside a repository, deshi skips step 2. If a Git worktree lacks this
directory at its root, deshi checks the corresponding directory in the
main worktree. Deshi skips harness-specific folders. Move or link a skill
directory into the shared location to make it available.

## Control who can use a skill

| Front matter | Effect |
| --- | --- |
| `disable-model-invocation: true` | Hide the skill from the model until you name it. |
| `user-invocable: false` | Disable the slash command for this skill. |
| `when_to_use` | Append this text to the description. |

Other settings, including `allowed-tools`, do not restrict what tools the
model can use. deshi leaves placeholders and inline commands in the
instructions. It tells the model how to interpret `${CLAUDE_SKILL_DIR}`,
`$ARGUMENTS`, and command substitutions.

## What the model sees

The `<skills>` block groups names by directory and shows up to 80
characters of each description, including `...` if cut short.
It takes at most 16 KB and can be shorter for a small context window.
To fit the list, deshi shortens descriptions first, then shows only
names, then omits some skills. It shortens entries from the nearest
directory last.

`deshi skills` shows which entries a model with a large window would see
by name only or miss entirely. Models with smaller windows may see fewer
entries. If a skill does not fit in the list, you can still request it
with `/name`. For a long skill, deshi includes the first part and tells
the model where to read the rest.

When a skill changes, appears, or disappears, deshi tells the model
with the next message. After compaction, deshi sends the list again
and names up to three recently requested skills. Automatic suggestions
are optional. A slash command explicitly requests the skill.

See [skills in a Go program](library.md#skills) to handle slash commands
in your own interface.
