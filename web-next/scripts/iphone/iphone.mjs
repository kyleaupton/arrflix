#!/usr/bin/env node
// Drives the installed app in the iPhone Simulator on a Mac, over SSH.
//
//   just iphone start              build the app, connect the Mac, start the driver
//   just iphone run COMMAND...     touch the phone and take screenshots
//   just iphone js 'EXPRESSION'    evaluate in the open app and print the answer
//   just iphone film NAME COMMAND...   the same as run, filmed: one picture of the frames that changed
//   just iphone update             move the open app to the newest build
//   just iphone stop               stop the driver, disconnect, serve a clean build
//
// Needs, in .env or the shell:
//   ARRFLIX_SIM_HOST     the Mac's SSH name. It needs Xcode, a booted simulator,
//                        and ffmpeg for `film`.
//   ARRFLIX_SIM_DEVICE   the simulator's id, when more than one is booted
//
// A `run` command is `shot:NAME`, `sleep:SECONDS`, or JSON for Drive.swift.
// Positions are in points from the top left:
//   {"do":"app","id":"com.apple.webapp"}       look in this app from now on
//   {"do":"tap","text":"Requests"}             or "x" and "y"; "hold" is the same
//   {"do":"drag","x":2,"y":400,"x2":380,"y2":400,"speed":600}
//   {"do":"type","keys":"hello"}   {"do":"home"}   {"do":"rotate","to":"left"}
//   {"do":"find","text":"Save"}    {"do":"tree"}
// An installed web app is com.apple.webapp, and the home screen is
// com.apple.springboard.
//
// The first time, open http://localhost:8487 in the phone's Safari, sign in, and
// add it to the home screen. Blur, real pushes and the feel of a gesture still
// need a real phone.

import { spawnSync } from 'node:child_process'
import { mkdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'

const here = fileURLToPath(new URL('.', import.meta.url))
const root = join(here, '../../..')
const shots = join(tmpdir(), 'arrflix-iphone')
// Drive.swift has the same folder.
const remote = '/tmp/arrflix-iphone'
const port = process.env.ARRFLIX_DEV_PHONE_PORT || '8487'
const host = process.env.ARRFLIX_SIM_HOST
const ssh = ['-o', `ControlPath=${tmpdir()}/arrflix-iphone-%C`]

function exec(command, args, options = {}) {
  const result = spawnSync(command, args, { cwd: root, encoding: 'utf8', ...options })
  if (result.error) throw result.error
  if (result.status !== 0) {
    throw new Error(`${command} failed: ${result.stderr || result.stdout || result.status}`)
  }
  return result.stdout
}

const onMac = (script) =>
  exec('ssh', [...ssh, host, 'bash -s'], {
    input: `set -e\nexport PATH="$PATH:/opt/homebrew/bin"\n${script}`,
  })

const inContainer = (args, options) =>
  exec('docker', ['compose', 'exec', '-T', '-w', '/app/web-next', 'arrflix-dev', ...args], options)

const connected = () => spawnSync('ssh', [...ssh, '-O', 'check', host]).status === 0

function device() {
  if (process.env.ARRFLIX_SIM_DEVICE) return process.env.ARRFLIX_SIM_DEVICE
  const { devices } = JSON.parse(onMac('xcrun simctl list devices booted --json'))
  const booted = Object.values(devices).flat()
  if (booted.length === 1) return booted[0].udid
  throw new Error(
    booted.length
      ? `Set ARRFLIX_SIM_DEVICE to one of: ${booted.map((d) => `${d.udid} (${d.name})`).join(', ')}`
      : 'No simulator is booted on the Mac.',
  )
}

const stopDriver = `pkill -f "test-without-building -project ${remote}/Drive.xcodeproj" || true`

function start() {
  if (!connected()) {
    exec(
      'ssh',
      [...ssh, '-fNM', '-o', 'ExitOnForwardFailure=yes', '-o', 'ServerAliveInterval=15'].concat([
        '-R',
        `${port}:localhost:${port}`,
        host,
      ]),
      { stdio: 'ignore' },
    )
  }
  const id = device()

  exec('just', ['web-next-phone'])
  inContainer(['node', 'scripts/iphone/addProbe.mjs'])

  onMac(`${stopDriver}
    mkdir -p ${remote} && cd ${remote} && rm -rf in out ready && mkdir in out`)
  exec('scp', [...ssh, '-rq', `${here}Drive.swift`, `${here}Drive.xcodeproj`, `${host}:${remote}/`])
  onMac(`cd ${remote}
    drive="-project ${remote}/Drive.xcodeproj -scheme Drive -destination id=${id} -derivedDataPath build"
    xcodebuild build-for-testing $drive < /dev/null > build.log 2>&1 || { grep error build.log >&2; exit 1; }
    nohup xcodebuild test-without-building $drive < /dev/null > run.log 2>&1 &
    for _ in $(seq 90); do [ -f ${remote}/ready ] && exit 0; sleep 1; done
    tail -20 ${remote}/run.log >&2; exit 1`)
  console.log('ready')
}

function drive(command) {
  JSON.parse(command)
  return onMac(`cd ${remote}
    n=$(($(ls in | wc -l) + 1))
    cat > next.json <<'COMMAND'
${command}
COMMAND
    mv next.json in/$n.json
    for _ in $(seq 400); do [ -f out/$n.json ] && exec cat out/$n.json; sleep 0.1; done
    echo "the driver did not answer" >&2; exit 1`)
}

function fetchPicture(from, name) {
  mkdirSync(shots, { recursive: true })
  const path = join(shots, `${name}.png`)
  exec('scp', [...ssh, '-q', `${host}:${remote}/${from}`, path])
  console.log(path)
}

async function run(commands) {
  for (const command of commands) {
    if (command.startsWith('sleep:')) {
      await sleep(Number(command.slice(6)) * 1000)
    } else if (command.startsWith('shot:')) {
      onMac(`cd ${remote}
        xcrun simctl io ${device()} screenshot shot.png 2> /dev/null
        sips -Z 1100 shot.png > /dev/null`)
      fetchPicture('shot.png', command.slice(5))
    } else {
      console.log(drive(command))
    }
  }
}

async function film(name, commands) {
  onMac(`cd ${remote}
    rm -f film.mp4
    nohup xcrun simctl io ${device()} recordVideo --codec h264 film.mp4 < /dev/null > /dev/null 2>&1 &
    echo $! > ${remote}/film.pid; sleep 2`)
  try {
    await run(commands)
  } finally {
    // simctl finishes the file when it is interrupted.
    onMac(`cd ${remote}; kill -INT $(cat film.pid); sleep 2`)
  }
  onMac(`cd ${remote}
    ffmpeg -nostdin -y -loglevel error -i film.mp4 -fps_mode vfr -frames:v 1 \\
      -vf 'select=gt(scene\\,0.002),scale=200:-1,tile=8x3' film.png`)
  fetchPicture('film.png', name)
}

async function js(expression) {
  const id = String(Date.now())
  const put = (text) =>
    inContainer(['sh', '-c', 'cat > node_modules/.phone/cmd.txt'], { input: text })
  put(`${id}\n${expression}`)
  try {
    for (let i = 0; i < 40; i++) {
      await sleep(250)
      const log = inContainer([
        'sh',
        '-c',
        `grep 'probe?id=${id}' /var/log/nginx/access.log || true`,
      ])
      const answer = log.match(/&r=(\S*) HTTP/)
      if (answer) return decodeURIComponent(answer[1])
    }
    throw new Error('No answer. Is the app open, and on a build made by `just iphone start`?')
  } finally {
    // A page that opens later would run it again.
    put('')
  }
}

const takeNewest = `(async () => {
  const registration = await navigator.serviceWorker.getRegistration()
  await registration.update()
  for (let i = 0; i < 30 && !registration.waiting; i++) await new Promise((r) => setTimeout(r, 200))
  if (!registration.waiting) return 'already the newest build'
  navigator.serviceWorker.addEventListener('controllerchange', () => location.reload())
  registration.waiting.postMessage('take-over')
  return 'updating'
})()`

function stop() {
  if (connected()) {
    onMac(stopDriver)
    exec('ssh', [...ssh, '-O', 'exit', host])
  }
  exec('just', ['web-next-phone'])
  console.log('stopped')
}

const [command, ...args] = process.argv.slice(2)
try {
  if (!host) throw new Error('Set ARRFLIX_SIM_HOST to the SSH name of a Mac with Xcode.')
  if (command === 'start') start()
  else if (command === 'stop') stop()
  else if (!connected()) throw new Error('Not connected. Run `just iphone start` first.')
  else if (command === 'run') await run(args)
  else if (command === 'film') await film(args[0], args.slice(1))
  else if (command === 'js') console.log(await js(args[0]))
  else if (command === 'update') console.log(await js(takeNewest))
  else throw new Error('Commands: start, run, js, film, update, stop')
} catch (e) {
  console.error(e.message)
  process.exitCode = 1
}
