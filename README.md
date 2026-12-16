# minecraft-town-builder

A bot that builds a town in a Minecraft world, as an example of running an automated builder beside a
self-hosted Minecraft server on [Infrared](https://darkshift.io), from Darkshift. It is one Go program with
no dependencies. It sends console commands to the admin API of a
[minecraft-server](https://github.com/save-the-world-org/minecraft-server), and its page shows the plan as
pictures before a block is placed.

The town is a round plaza, 170 blocks out from its centre. The Darkshift goat stands in the middle, 190
blocks tall on a plinth that carries its name. Around it, 120 blocks out, stands a monument for each tool
Darkshift builds on: Kubernetes, Argo CD, Substrate, Gitea, OpenTofu, Cloudflare, Envoy and PostgreSQL.
A road runs from the centre to each one, a ring road joins them, and lamps line the roads.

![The plaza from above: the goat's plinth at the centre, a road to each monument on the ring, the ring road and the lamps](docs/plan.png)

![The Darkshift goat in blocks, on its plinth, seen from the front](docs/goat.png)

## What it does

- **Pictures become blocks.** Each monument is an image scaled to its height. Every pixel that is at least
  half opaque becomes the nearest of 18 solid blocks: the 16 concretes, snow and smooth quartz. Nearest is
  measured in Oklab, where equal distances look equal to the eye. Transparent pixels stay empty.
- **A page that shows the plan** at `/`: the plaza from above and every monument from the front, drawn
  from the blocks that will be placed, with the block and command counts, the build's progress, and where
  to stand in the game. The same as JSON at `/status.json`.
- **Build, Stop and Clear**, each a POST. Build empties the air over the plaza first, so building twice
  gives the same town. Stop ends the job after the command it is on, and Build then carries on from there.
  Clear takes the town away: air over the plaza and a floor of grass.
- **Fills, not single blocks.** Rows of the same block become one `fill`, rows that repeat become one
  taller `fill`, and no `fill` is over the game's limit of 32,768 blocks. All coordinates are absolute.
- **The chunks are loaded for the length of the work** with `forceload add`, in pieces of at most 256
  chunks, and released with `forceload remove` at the end, also after a stop or a failure.
- **It reads the game's answers.** The server's console answers a command only in its log, so the builder
  sends 32 commands, reads the log, and goes on once the game has answered each one. A fill that found its
  chunk not loaded yet is sent again. A command the game refuses ends the build with the game's own words.
- **Lit at night.** A sheet of the game's invisible light block stands before and behind each picture, the
  names on the plinths are sea lanterns, and so are the lamps.

The default town is 431,667 blocks in 8,411 commands. Against a server on the same machine, with 20 ms
between commands, a town of this size was built in just under four minutes. Against a server on Infrared
with one CPU, across the internet, it took 26 minutes.

## Run it on Infrared

Run it as a second Product in the same org as your Minecraft server.

1. Make a Product from this repo.
2. Set the variable `MINECRAFT_ADMIN_URL` to the HTTPS address of the Minecraft server's environment, such
   as `https://minecraft-server.example.com`.
3. Set `ADMIN_TOKEN` and mark it secret. Its value is the Minecraft server's own `ADMIN_TOKEN`.
4. Keep the environment's address signed-in only: whoever can open the page can press Build and Clear. To
   ask for a token as well, set `BUILDER_TOKEN` and mark it secret.
5. Open the environment's address. Look at the plan, then press **Build**.
6. In the game, go to where the page says to stand. From the default centre that is
   `/tp @s 0 65 95 180 -35`.

Without `ADMIN_TOKEN` the service still runs and shows the plan, and the page says what to set.

The Minecraft server must be running: its admin API takes commands only in the phase `running`, and the
builder says so when it is not. The town is written for Minecraft Java 26.3, the version minecraft-server
pins.

## Before you build

- **Build replaces what is there.** Everything over the plaza, from the floor up to three blocks above the
  goat, becomes air, and the floor becomes stone bricks. Pick `TOWN_X` and `TOWN_Z` away from anything you
  want to keep, or take a snapshot on the Minecraft server's admin page first.
- **Clear does not bring the land back.** It leaves a round floor of grass at `GROUND_Y` and air above.
- **The floor is one block thick** at `GROUND_Y`. Over a valley or the sea it is a deck, and in a hill it
  is a cut. Water or sand at the plaza's edge can run or fall onto it.
- **Releasing the chunks releases all of them under the plaza**, also any you had marked with `forceload`
  yourself.

## Change the monuments

The ring is data. Set `LOGOS` to a JSON list of one to eight monuments, in order around the ring:

```json
[
  {"name": "Kubernetes", "url": "https://raw.githubusercontent.com/cncf/artwork/main/projects/kubernetes/icon/color/kubernetes-icon-color.png", "color": "blue"},
  {"name": "Helm", "color": "light_blue"}
]
```

- `name` is written in block letters on the plinth, 13 characters at most.
- `url` is a PNG, fetched when the service starts and kept in memory. Only PNG is read. One with a
  transparent background works best: an opaque background becomes a wall.
- `color` is a dye colour such as `orange` or `light_blue`. A monument with no `url`, or whose logo could
  not be fetched, is a signboard of that colour with the name in block letters. The page says when that
  happened, and **Fetch the logos again** tries once more.

The default list is `defaultTools` in `logos.go`, and the town's measures are the constants at the top of
`plan.go`.

## The logos are their projects'

The logos of Kubernetes, Argo, Substrate, Gitea, OpenTofu, Cloudflare, Envoy and PostgreSQL belong to
their projects and owners. None of them is in this repository. The service fetches each one from its
project's own artwork when it starts:

| Monument | Fetched from |
|---|---|
| Kubernetes, Argo CD, OpenTofu, Envoy | [cncf/artwork](https://github.com/cncf/artwork) |
| Substrate | [agent-substrate/substrate](https://github.com/agent-substrate/substrate), `logo/` |
| Gitea | [go-gitea/gitea](https://github.com/go-gitea/gitea), `public/assets/img/` |
| Cloudflare | [cloudflare/cloudflare-docs](https://github.com/cloudflare/cloudflare-docs), `public/` |
| PostgreSQL | [postgresql.org](https://www.postgresql.org/about/press/presskit/) |

The goat in `assets/` is Darkshift's own, from its brand kit. Showing a project's logo here means Darkshift
uses that project. It does not mean the project endorses Darkshift or this repository.

## Run it here

```sh
make run     # the page on http://localhost:8081, beside a minecraft-server on :8080
make test    # the tests
make verify  # build, vet and tests
```

Set `ADMIN_TOKEN` to the Minecraft server's admin token before `make run`.

## Variables

| Variable | Default | What it is |
|---|---|---|
| `MINECRAFT_ADMIN_URL` | none | The Minecraft server's address, such as `https://minecraft-server.example.com`. |
| `ADMIN_TOKEN` | none | The Minecraft server's admin token. Mark it secret. It is sent only to that server, and never logged or shown. |
| `TOWN_X`, `TOWN_Z` | `0`, `0` | The town's centre. |
| `GROUND_Y` | `64` | The y of the plaza's floor. At 64 the goat's top is y=287. Nothing is built above y=315. |
| `LOGOS` | the eight tools | A JSON list that replaces the ring's monuments. See above. |
| `COMMAND_DELAY` | `20ms` | The pause between two commands. |
| `BUILDER_TOKEN` | none | When set, Build, Stop, Clear and Fetch the logos again need it: the form field `token` or the header `X-Builder-Token`. Mark it secret. |
| `PORT` | `8080` | The page. |

## Routes

| Route | What it does |
|---|---|
| `GET /` | The page. |
| `GET /status.json` | The plan's numbers and the job's progress. |
| `GET /plan/map.png` | The plaza from above. |
| `GET /plan/monument/<n>.png` | A monument from the front. 0 is the goat. |
| `POST /build` | Start the build, or carry on a stopped one. The form field `fresh=1` begins again. |
| `POST /stop` | Stop the job after the command it is on. |
| `POST /clear` | Take the town away. |
| `POST /logos` | Fetch the logos again and lay the town out again. |

A POST answers JSON when the request has `Accept: application/json`, and otherwise sends the browser back
to the page.

## What does not exist yet

- **Progress is kept in memory.** After a restart of this service, Build begins again from the start. That
  gives the same town.
- **Monuments stand along the world's axes.** Each faces the centre along whichever axis is nearer, so on
  the ring they are turned up to 22.5 degrees from it.
- **A picture reads mirrored from behind.** The names on the plinths read correctly from both sides.
- **No SVG.** A logo must be a PNG.

## Not affiliated

Minecraft is a trademark of Mojang Synergies AB. This project is not affiliated with or endorsed by Mojang
or Microsoft, and ships none of their software.
