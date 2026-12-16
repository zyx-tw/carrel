---
title: Themes
description: Give the pages of your site your lab's name, logo, colors, fonts and corner radii with one JSON file.
type: task
audience: site admins
verified: v0.69.0, 2026-12-16
---

A theme is a JSON file of values. You write it on your own site: it needs no pull request and no new
release. Carrel checks every value, so a theme cannot add CSS or load anything from another host.

It changes every page Carrel serves: the home page, sign-in with Carrel accounts, the machine and
admin pages, and the page that asks whether an application may act for you. A sign-in page that
belongs to your issuer, such as Keycloak's, keeps its own look.

![The machines page of a site with the theme on this page, in light mode: the WiseLab logo and name at the top left, a green New machine button](../images/themes-light.png)

![The same page in dark mode](../images/themes-dark.png)

## Before you begin

- Your site runs v0.69.0 or later. v0.68.0 takes the 2 built-in names only, and older releases have
  no themes.
- You have a root shell on the first exit node. The control plane is container 100 there.
- You have your logo as an SVG, PNG, JPEG or WebP file, if you want one.

## Use a built-in theme

Carrel carries 2 themes: `zyx`, the default, and `winlab`. To use one, set its name in
`/etc/carrel/config.json` in container 100:

```json
"theme": "winlab"
```

Then go to [Check and apply](#check-and-apply).

## Write your own theme

1. Save this as `theme.json` on the first exit node. It is a complete theme, with every key.

   ```json
   {
     "name": "WiseLab",
     "home": "https://wiselab.example.org",
     "owner": "NTUST WiseLab",
     "logo": "wiselab.svg",
     "font": "inter",
     "font_mono": "jetbrains-mono",
     "layout": "shell",
     "radius": { "control": "8px", "inner": "4px", "item": "6px", "menu": "10px", "surface": "16px" },
     "colors": {
       "light": {
         "background": "#fbfdfc",
         "foreground": "#16211d",
         "primary": "#0b6b4f",
         "primary-foreground": "#ffffff",
         "muted": "#edf3f0",
         "muted-foreground": "#56655f",
         "destructive": "#c62828",
         "border": "#16211d1f",
         "input": "#16211d2e",
         "ring": "#0b6b4f",
         "data-low": "oklch(0.52 0.09 185)",
         "data-mid": "oklch(0.55 0.112 85)",
         "data-high": "oklch(0.577 0.245 27.325)"
       },
       "dark": {
         "background": "#101614",
         "foreground": "#dbe5e0",
         "primary": "#4cc79c",
         "primary-foreground": "#08130f",
         "muted": "#1e2825",
         "muted-foreground": "#8fa099",
         "destructive": "#ff6b61",
         "border": "oklch(1 0 0 / 10%)",
         "input": "oklch(1 0 0 / 15%)",
         "ring": "#4cc79c",
         "data-low": "oklch(0.78 0.1 185)",
         "data-mid": "oklch(0.84 0.12 85)",
         "data-high": "oklch(0.704 0.191 22.216)"
       }
     }
   }
   ```

2. Change the values. Every key is optional, and what you leave out is the default theme's. Only
   `colors.dark` is all or nothing. [Keys](#keys) has the limits of each one.

3. Save your logo beside it, under the name in `logo`. To try the steps with no logo of your own, save
   this as `wiselab.svg`:

   ```xml
   <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="#0b6b4f"/><path d="M5 7l3.5 10L12 9l3.5 8L19 7" fill="none" stroke="#fff" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/></svg>
   ```

4. Copy both files into container 100, where the user `carrel` can read them:

   ```sh
   pct push 100 theme.json /etc/carrel/theme.json --perms 644
   pct push 100 wiselab.svg /etc/carrel/wiselab.svg --perms 644
   ```

5. Keep a copy of the configuration, then set `theme` in it to the path of the file:

   ```sh
   pct exec 100 -- cp -p /etc/carrel/config.json /etc/carrel/config.json.before-theme
   pct exec 100 -- python3 -c '
   import json
   path = "/etc/carrel/config.json"
   config = json.load(open(path))
   config["theme"] = "/etc/carrel/theme.json"
   json.dump(config, open(path, "w"), indent=2)'
   ```

## Check and apply

1. Check the configuration as the user `carrel`. The check then also finds a file that user cannot
   read.

   ```sh
   pct exec 100 -- runuser -u carrel -- /usr/local/bin/carrel -check-config -config /etc/carrel/config.json
   ```

   It prints `{"configuration":"ok"}`. Anything else is the reason the theme is refused: look it up
   in [Errors](#errors). Do not go on until the check passes.

2. Restart Carrel. The site is away for a few seconds, and running machines do not notice.

   ```sh
   pct exec 100 -- systemctl restart carrel
   ```

Carrel reads the theme file only when it starts. After each later edit to the file, do these 2 steps
again.

## Verify

1. Ask the site for its stylesheet, with your site's name in the address. It has your main color:

   ```sh
   curl -s https://carrel.example.org/web/theme.css | grep -m1 -- --primary:
   ```

   With the example, it prints `--primary: #0b6b4f;`.

2. Look for a refused theme in the log. This prints nothing when the theme is in use:

   ```sh
   pct exec 100 -- journalctl -u carrel --since -5min | grep theme_refused
   ```

3. Open the site in a browser, in light mode and in dark mode. Check that text is easy to read on
   `background`, on `muted` and on the main button.

## Roll back

To go back to the look you had, put the copy of the configuration back, then
[check and apply](#check-and-apply):

```sh
pct exec 100 -- cp -p /etc/carrel/config.json.before-theme /etc/carrel/config.json
```

To go back to the default look, remove `theme` from `config.json`, then check and apply.

### Before you roll Carrel back to an older release

> [!WARNING]
> An older release does not start with a `theme` it does not know. Change the key before you roll back.

| Release | What `theme` takes | Do this first |
| --- | --- | --- |
| v0.69.0 and later | A built-in name, a path or an object | Nothing |
| v0.68.0 | `zyx` or `winlab` | Change a path or an object to one of the 2 names, or remove `theme` |
| v0.67.3 and older | No such key | Remove `theme` |

## Keys

`theme` in `config.json` takes one of 3 forms:

- A built-in name: `zyx` or `winlab`.
- The absolute path of a theme file in container 100.
- The theme itself, as an object. Its `logo` is then an absolute path or a data URI.

A theme file takes these keys. The defaults are the values of `zyx`.

{{theme-keys}}

### The fonts

Carrel serves these fonts itself. A theme cannot name another font.

{{theme-fonts}}

### The 2 layouts

| | `plain` | `shell` |
| --- | --- | --- |
| Corners | 2: the trail and the links | 4: also the version, and the year with `owner` |
| Labels | Capitals, with the current page in brackets | As written |
| Menus | Solid | Frosted |
| Made for | [ui.zyx.tw](https://ui.zyx.tw) | [ui.winlab.tw](https://ui.winlab.tw) |

### A logo that follows dark mode

Carrel serves 1 logo for both modes. An SVG can change its own colors with a rule inside it:

```xml
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
  <style>path { fill: #16211d } @media (prefers-color-scheme: dark) { path { fill: #dbe5e0 } }</style>
  <path d="M2 4h4l3 11 3-11 3 11 3-11h4l-5 16h-4l-1-4-1 4H7z"/>
</svg>
```

### The built-in themes

Start from one of these files if you want to change only a few values.

`zyx`:

{{theme-builtin zyx}}

`winlab`:

{{theme-builtin winlab}}

## Errors

The check prints one line of JSON, and its `error` has the reason. A deploy runs the same check and
stops before it changes anything.

A site that starts with a bad theme still runs. It uses the `zyx` look and logs `theme_refused` with
the same reason.

| The message has | Cause | Fix |
| --- | --- | --- |
| `unknown field "css"` | The file has a key that is not in [Keys](#keys) | Remove the key. A theme takes no CSS |
| `invalid character` | The file is not valid JSON, often because of a comma after the last value | Run `python3 -m json.tool theme.json`, which names the line |
| `is not zyx, winlab or the absolute path of a theme file` | `theme` is a relative path, or a name that does not exist | Write the full path, such as `/etc/carrel/theme.json` |
| `no such file or directory` | The theme or its logo is not in container 100 | Copy it there with `pct push` |
| `permission denied` | The user `carrel` cannot read the file | Push it again with `--perms 644` |
| `has an unknown key "accent"` | `radius` or `colors` has a key that is not in the tables | Use one of the keys the message lists |
| `colors.dark is missing "foreground"` | `colors.dark` has some of the colors and not all | Set every color, or leave out `colors.dark` |
| `is not a color` | The value is a color name, `rgb()` or a misspelled code | Write hex or `oklch()` |
| `is out of range` | A number in `oklch()` is too large | Lightness goes to 1, chroma to 0.5, hue to 360, opacity to 100% |
| `is not a length from 0 to 48px` | A radius has another unit, or is too large | Write it in `px` or `rem` |
| `is not one of: inter, jetbrains-mono, maple-mono, system` | `font` or `font_mono` names another font | Use one of the 4 |
| `is not one of: plain, shell` | `layout` has another value | Use one of the 2 |
| `must be an https address` | `home` is http, or not a full address | Write it as `https://lab.example.org` |
| `home needs a name to link from` | `home` is set and `name` is not | Set `name` too |
| `must be one line of at most 40 characters` | `name` or `owner` is too long | Shorten it |
| `not a web address` | `logo` is a link | Download the file and copy it into container 100 |
| `is not a regular file of at most 256 KiB` | The logo is too large | Make it smaller. It shows 20px high |
| `logo is not an SVG, PNG, JPEG or WebP image` | The file has another format, whatever its name says | Convert it |

## Backups

The nightly backup of the control plane keeps the theme file and its logo with the configuration. See
[Upgrade and rollback](../../operator-handbook.md#upgrade-and-rollback).

## Related

- [Change the configuration](change-the-configuration.md)
- [config.json reference](../reference/config.md)
- [Configuration errors](../troubleshooting/configuration.md)
