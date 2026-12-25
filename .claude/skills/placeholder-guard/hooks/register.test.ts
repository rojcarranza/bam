import { describe, expect, mock, test } from 'claude-code/testing'
import type { On } from 'claude-code'

// The owner's ask (issue #69, placeholder-guard): Claude cannot put a private name into this
// public repository by writing a file, committing or posting to GitHub; the refusal names the
// rule and the fix; a link that looks like a real Bamboo is pointed out, not refused.
// What counts as a private name belongs to tools/checknames and its own tests: here a stand-in
// answers for it, and the tests hold what the guard hands over and does with the answer.

// The test runner sets import.meta.url; its types do not say so.
declare global {
  interface ImportMeta { url: string }
}

const REPO = new URL('../../../..', import.meta.url).pathname.replace(/\/$/, '')
const OK = { result: { stdout: '', stderr: '', interrupted: false } } as never
const FAIL = 'fail: this text: "proj-ci" is on your private names list\nnext: write PROJ instead\n'
const NOTE = 'note: this text: https://bamboo.work.internal looks like a real Bamboo\n'

type World = { files?: Record<string, string>; ignored?: string[]; go?: 'missing' | 'broken'; root?: 'unknown' }

// Stands in for the check, git and the disk beneath the guard, and records what each was given.
const world = (on: On, { files = {}, ignored = [], go, root }: World = {}) => {
  const seen = { folders: [] as (string | undefined)[], ran: 0 }
  mock.env(on, { HOME: '/home/jdoe' })
  on('session.root', () => {
    if (root === 'unknown') throw new Error('no session root')
    return { value: REPO }
  })
  on('fs.read', ($, e) => {
    const text = Object.entries(files).find(([name]) => e.path === name || e.path.endsWith(`/${name}`))?.[1]
    if (text === undefined) throw new Error(`ENOENT: ${e.path}`)
    return { value: text }
  })
  on('process.run', ($, e) => {
    const answer = (exitCode: number, stdout = '', stderr = '') => ({ value: { exitCode, stdout, stderr, isStdoutTruncated: false, isStderrTruncated: false } })
    if (e.argv[0] === 'git') return answer(ignored.includes(e.argv.at(-1)!) ? 0 : 1)
    if (go === 'missing') throw new Error('cannot start sh')
    if (go === 'broken') return answer(1, 'error: git grep: no origin/main\n')
    const text = e.init?.stdin ?? ''
    seen.folders.push(e.init?.cwd)
    const isPrivate = text.includes('proj-ci')
    return answer(isPrivate ? 1 : 0, (isPrivate ? FAIL : '') + (text.includes('bamboo.work.internal') ? NOTE : ''))
  })
  on('tool.call', () => { seen.ran += 1; return OK })
  return seen
}

const write = (file_path: string, content: string) => ({ tool: 'Write', file_path, content }) as const
const edit = (file_path: string, new_string: string) => ({ tool: 'Edit', file_path, old_string: 'x', new_string }) as const
const bash = (command: string) => ({ tool: 'Bash', command }) as const

describe('refuses a private name, says the rule and the fix, and runs nothing', () => {
  for (const [name, call, files] of [
    ['in a new file', write(`${REPO}/docs/a.md`, 'see proj-ci')],
    ['in a new file\'s path', write(`${REPO}/docs/proj-ci.md`, 'hello')],
    ['in an edit', edit(`${REPO}/README.md`, 'see proj-ci')],
    ['in a commit message', bash('git commit -m "fix: run proj-ci"')],
    ['in a heredoc commit message', bash("git add -A && git commit -m \"$(cat <<'EOF'\nfix: a\n\nrun proj-ci\nEOF\n)\"")],
    ['in a commit with git options before it', bash('git -c user.name="J Doe" -C . commit -m "proj-ci"')],
    ['in a tag message', bash('git tag -a v1 -m "proj-ci"')],
    ['in a pull request', bash('gh-axi pr create --title "proj-ci" --body "Closes #1"')],
    ['in a body file', bash('gh-axi pr create --title t --body-file body.md'), { 'body.md': 'proj-ci' }],
    ['in a quoted body file beside a cd', bash(`cd ${REPO}/docs && gh-axi issue comment 4 --body-file="my body.md"`), { [`${REPO}/docs/my body.md`]: 'proj-ci' }],
    ['in an API request file', bash('gh-axi api POST /repos/o/r/issues --input body.json'), { 'body.json': '{"title":"proj-ci"}' }],
    ['in a comment sent with plain gh', bash('gh pr comment 4 --body "proj-ci"')],
  ] as const) {
    test(name, async ($, on) => {
      const seen = world(on, { files })
      const r = await $.tool.call(call)
      expect(r.deny).toContain('placeholder-guard')
      expect(r.deny).toContain('"proj-ci" is on your private names list')
      expect(r.deny).toContain('write PROJ instead')
      expect(seen.ran).toBe(0)
      expect(seen.folders).toEqual([REPO])
    })
  }
})

describe('lets through', () => {
  for (const [name, call, ignored] of [
    ['a clean file', write(`${REPO}/docs/a.md`, 'see PROJ')],
    ['a file outside the repository', write('/home/jdoe/.config/bam/config.yaml', 'url: https://proj-ci')],
    ['a file beside the repository with its name in front', write(`${REPO}-notes/a.md`, 'proj-ci')],
    ['a file git ignores', write(`${REPO}/.env`, 'BAM_URL=https://proj-ci'), [`${REPO}/.env`]],
    ['a command that only reads', bash('grep -rn proj-ci . | head')],
    ['a build on a real server', bash('bam plan list -s https://proj-ci')],
    ['a commit in another folder', bash('cd /home/jdoe/notes && git commit -m "proj-ci"')],
    ['a commit in another folder, spelled from home', bash('git -C ~/notes commit -m "proj-ci"')],
    ['a clean commit', bash('git commit -m "fix: run PROJ"')],
  ] as const) {
    test(name, async ($, on) => {
      const seen = world(on, { ignored: ignored === undefined ? [] : [...ignored] })
      const r = await $.tool.call(call)
      expect(r.deny).toBeUndefined()
      expect(seen.ran).toBe(1)
    })
  }
})

test('points out a real Bamboo to Claude and lets the write through', async ($, on) => {
  const seen = world(on)
  const r = await $.tool.call(write(`${REPO}/docs/a.md`, 'https://bamboo.work.internal'))
  expect(seen.ran).toBe(1)
  expect(r.context?.join('\n')).toContain('https://bamboo.work.internal looks like a real Bamboo')
})

// make check looks at files and commits again before a push; nothing looks at a GitHub post again.
for (const [name, broken] of [
  ['the check cannot start', { go: 'missing' }],
  ['the check cannot run', { go: 'broken' }],
  ['the guard itself fails', { root: 'unknown' }],
] as const) {
  test(`when ${name}, a write goes through with a word to Claude and a post does not`, async ($, on) => {
    const seen = world(on, broken)
    for (const call of [write(`${REPO}/docs/a.md`, 'hello'), bash('git commit -m "docs: a"')]) {
      const r = await $.tool.call(call)
      expect(r.deny).toBeUndefined()
      expect(r.context?.join('\n')).toContain('could not check')
    }
    expect(seen.ran).toBe(2)
    const post = await $.tool.call(bash('gh-axi pr create --title t --body "Closes #1"'))
    expect(post.deny).toContain('could not check')
    expect(seen.ran).toBe(2)
  })
}

test('a post is refused when its body file cannot be read, unless the command writes the body itself', async ($, on) => {
  const seen = world(on)
  for (const command of ['gh-axi pr create --title t --body-file "$BODY"', 'cat body.md | gh-axi pr comment 4 --body-file -']) {
    const r = await $.tool.call(bash(command))
    expect(r.deny).toContain('could not check')
  }
  expect(seen.ran).toBe(0)
  const r = await $.tool.call(bash("cat > b.md <<'EOF'\nhello\nEOF\ngh-axi pr comment 4 --body-file b.md"))
  expect(r.deny).toBeUndefined()
  expect(seen.ran).toBe(1)
})
