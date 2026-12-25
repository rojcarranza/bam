import type { EngineInterface, Register, ToolCallResult } from 'claude-code'

// One shell word, quotes and all.
const WORD = String.raw`(?:"[^"]*"|'[^']*'|[^\s"';&|()])+`
const COMMIT = new RegExp(String.raw`\bgit(?:\s+-[cC]\s+${WORD}|\s+-${WORD})*\s+(?:commit|tag)\b`)
const POST = /\bgh(?:-axi)?\s/
const TEXT_FILE = new RegExp(String.raw`\s(?:--body-file|--notes-file|--file|--input|-F)[=\s]\s*(${WORD})`, 'g')
const FOLDER = new RegExp(String.raw`(?:\bcd|\bgit\s+-C)\s+(${WORD})`)

// A session outside a login shell may not have Go on its PATH.
const CHECK = 'PATH="$HOME/.local/go/bin:$HOME/go/bin:$PATH" exec go run ./tools/checknames -text'
const LATER = 'could not check this text (make check does before a push)'

const unquote = (word: string) => word.replace(/["']/g, '')
const isUnder = (path: string, folder: string) => path === folder || path.startsWith(`${folder}/`)
// The repository whose .claude/skills this mod sits in.
const repository = (modFolder: string) => modFolder.slice(0, modFolder.lastIndexOf('/.claude/skills/'))

// Hands Claude the notes beside the result of a call that ran.
const withNotes = <R extends ToolCallResult>(ran: R, name: string, notes: readonly string[]): R =>
  notes.length === 0 || ran.deny !== undefined ? ran : { ...ran, context: [...(ran.context ?? []), `${name}: ${notes.join('\n')}`] }

type Findings = { refusal?: string; notes: string[]; problem?: string }

// Asks tools/checknames, which owns the rule, about `text`. `go run` exits 1 whatever the program
// answered, so the lines it prints tell a private name from a check that could not run.
const ask = async ($: EngineInterface, repo: string, text: string): Promise<Findings> => {
  try {
    const ran = await $.process.run(['sh', '-c', CHECK], { cwd: repo, stdin: text, timeoutMs: 120_000 })
    const lines = ran.stdout.split('\n')
    const notes = lines.filter(l => l.startsWith('note: '))
    if (ran.exitCode === 0) return { notes }
    if (lines.some(l => l.startsWith('fail: '))) return { notes, refusal: lines.filter(l => /^(fail|next): /.test(l)).join('\n') }
    return { notes, problem: (ran.stdout + ran.stderr).trim() }
  } catch (err) {
    return { notes: [], problem: String(err) }
  }
}

export const register: Register = on => {
  on('tool.call', { tool: ['Write', 'Edit'] }, async ($, e, next) => {
    const repo = repository($.plugin.root)
    // A session that moved to a worktree outside this folder still writes to this repository.
    const top = [repo, await $.session.root()].find(folder => isUnder(e.file_path, folder))
    if (top === undefined) return next(e)
    const text = e.tool === 'Write' ? e.content : e.new_string
    const { refusal, notes, problem } = await ask($, repo, `${e.file_path.slice(top.length + 1)}\n${text}`)
    if (refusal !== undefined) {
      const ignored = await $.process.run(['git', 'check-ignore', '-q', '--', e.file_path], { cwd: top })
      return ignored.exitCode === 0 ? next(e) : { deny: `${$.plugin.name}: ${e.file_path} was not written.\n${refusal}` }
    }
    if (problem !== undefined) notes.push(`${LATER}: ${problem}`)
    return withNotes(await next(e), $.plugin.name, notes)
  }).catch(async ($, e, next) => withNotes(await next(e), $.plugin.name, [`${LATER}: ${next.error.message}`]))

  on('tool.call', { tool: 'Bash' }, async ($, e, next) => {
    const isPost = POST.test(e.command)
    if (!isPost && !COMMIT.test(e.command)) return next(e)

    const repo = repository($.plugin.root)
    const home = (await $.env.get('HOME')) ?? '~'
    const folder = unquote(FOLDER.exec(e.command)?.[1] ?? '').replace(/^(~|\$HOME)(?=\/|$)/, home)
    const root = await $.session.root()
    if (folder.startsWith('/') && !isUnder(folder, repo) && !isUnder(folder, root)) return next(e)

    const texts = [e.command]
    const problems: string[] = []
    for (const [, word = ''] of e.command.matchAll(TEXT_FILE)) {
      const name = unquote(word)
      const path = name.startsWith('/') || folder === '' ? name : `${folder}/${name}`
      try {
        texts.push(await $.fs.read(path))
      } catch {
        // A heredoc writes the file, or feeds it in, from text already in the command.
        if (!e.command.includes('<<')) problems.push(`cannot read ${name}; name a file that exists`)
      }
    }
    const { refusal, notes, problem } = await ask($, repo, texts.join('\n'))
    if (refusal !== undefined) return { deny: `${$.plugin.name}: the command did not run.\n${refusal}` }
    if (problem !== undefined) problems.push(problem)
    if (problems.length > 0 && isPost) return { deny: `${$.plugin.name}: could not check what this posts to a public repository: ${problems.join('; ')}` }
    if (problems.length > 0) notes.push(`${LATER}: ${problems.join('; ')}`)
    return withNotes(await next(e), $.plugin.name, notes)
  }).catch(async ($, e, next) =>
    POST.test(e.command) && !next.called
      ? { deny: `${$.plugin.name}: could not check what this posts to a public repository: ${next.error.message}` }
      : withNotes(await next(e), $.plugin.name, [`${LATER}: ${next.error.message}`]),
  )
}
