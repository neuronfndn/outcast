# Outcast design

Outcast's look comes from **Universal Basic Interface 1.0 (UBI)**, a UI kit in Figma by Neuron. This file and `docs/design/` hold everything from it, so **don't call Figma for anything on that page**. Call it again only if the page itself changes.

Status: the kit is recorded and translated to CSS. No Outcast screen uses it yet. The screens wait for reference designs from other Git forges.

## Where things are

| File | What it is |
|---|---|
| [docs/design/ubi.css](docs/design/ubi.css) | The kit as CSS, light and dark. The source of truth for values. |
| [docs/design/ui-kit.html](docs/design/ui-kit.html) | Every component in both themes. Open it in a browser. |
| `docs/design/reference/ubi-page.png` | The whole Figma page at full size. Page point (x, y) is at pixel (x, y + 607). |
| `docs/design/reference/*.png` | Close-ups: type and colours, buttons and inputs, controls, dialogs, search, experiments. |
| `docs/design/reference/ubi-layers.txt` | All layers. `#STYLES` numbers each style; `#LAYERS` lines are `depth\|id\|type\|name\|x,y,w,h\|style\|text`. |
| `docs/design/reference/ubi-tokens.json` | All variables, colour styles, text styles and effect styles in the Figma file. |

Source: file key `L0sFrezqK9pW1slOyDKAMi`, page `1650:85`, read on 2026-12-22.

The kit's sample wording ("Pick how gay you are", the Obama text) is placeholder copy. Take the layout, not the words.

## The feel

Soft, physical controls on very plain surfaces. The background is almost flat. Anything you can press looks like a small moulded object.

1. **Light comes from above.** Raised things have a bright top edge, a gradient that darkens downwards and a thin bright line at the bottom. Sunken things (inputs, slider rails, switch tracks) are the reverse: dark at the top, bright lip underneath.
2. **Colour is rare.** Screens are grey. Blue, green and red mark an action or a state.
3. **The main button is the opposite of the page:** black in light mode, silver in dark mode. Blue is a second kind of emphasis, not the default.
4. **Big round corners, no hard outlines.** Edges come from light and shadow.
5. **A bit of personality:** wavy underlines, the four-point star, lowercase mono labels. One per screen at most.

## Type

Inter for everything, with DM Mono for small labels and Redaction for one-off hero titles.

| Style | Weight | Size / line height | Letter spacing | Class |
|---|---|---|---|---|
| Display | 600 | 56 / 100% | -5% | `.display` |
| Heading 1 | 600 | 42 / auto | -2.5% | `.h1` |
| Heading 2 | 600 | 32 / auto | -2.5% | `.h2` |
| Heading 3 | 600 | 24 / auto | -2.5% | `.h3` |
| Label (active) | 500 | 16 / auto | 0 | `.label-active` |
| Label, body text | 400 | 16 / 150% | 0 | default |
| Caption | 400 | 14 / 150% | 0 | `.caption` |
| Button text | 500 | 16 / 140% | 0 | `.btn` |
| Chip, mono label | 400 | 14 / 140%, lowercase | -2% | `.chip` |
| Search placeholder | 400 | 16 / 140%, DM Mono, lowercase | -2% | |
| Hero title | 400 | 48 / auto, Redaction | 0 | |
| Big number | 600 | 64 / auto, `#ffcc00` | -2.5% | `.big-number` |

Section titles on the page are Display with -6% spacing and a wavy underline (`.squiggle`).

## Colour

| Name | Light | Dark | Variable |
|---|---|---|---|
| Red | `#ff0037` | `#ff3a58` | `--red` |
| Orange | `#f76700` | `#ff911c` | `--orange` |
| Yellow | `#c08700` | `#ffd231` | `--yellow` |
| Green | `#41a900` | `#84e547` | `--green` |
| Blue | `#0090ff` | `#23a0ff` | `--blue` |
| Purple | `#a938d6` | `#e358f6` | `--purple` |
| Background | `#f9f9f9` | `#141414` | `--bg` |
| On surface (headings) | `#2a2a2a` | `#f9f9f9` | `--on-surface` |
| Text | `#2a2a2a` at 80% | `#f9f9f9` at 64% | `--text` |
| Secondary | `#2a2a2a` at 45% | `#f9f9f9` at 45% | `--secondary` |
| Big and scary | `#ff406d` | `#ff406d` | `--scary` |

Also measured: light dialogs `#efefef`; empty tracks `#dddddd` light, `#2f2f2f` dark; the kit's dark swatch panel is white at 12% with a white 7% border.

The Figma file also has a Threads palette, pastels, "Chef", gold and "Holo" colours. The UBI page barely uses them, so they are not part of this design. Their values are in the tokens file.

## Shape and spacing

- **Corners:** checkbox 8, controls and panels 16, dialog 20, large dialog 24, tracks 100. Figma's slider and switch knobs also use 8 or a full circle.
- **Spacing steps:** 8, 10, 12, 16, 20, 24, 32, 48.
- **Heights:** button 42, input 48, input with a button 55, chip 36, switch 32, slider thumb 24, checkbox and radio 20.

## Components

Exact values are in `ubi.css`. Figma IDs are for finding things in the layer dump.

**Buttons** (set `1661:105`), 42 high, 10/16 padding, corner 16.

| Kind | Class | Looks like | Use |
|---|---|---|---|
| Normal | `.btn` | Dark: nearly black. Light: pale grey | Cancel, secondary actions |
| Active | `.btn-active` | Dark: silver. Light: black | The one main action |
| Tinted | `.btn-tinted` | Blue | Emphasis |
| Destructive ("Evil") | `.btn-evil` | Pink-red | Deleting |
| Green | `.btn-green` | Bright green | Suggested for Merge |

In a dialog a single button fills the width; two share it with a gap of 8. The "experiments" area also has orange, yellow and purple buttons and earlier versions of the others. The CSS follows the control panels (effect style `button v5`) for black, silver, blue and green, and the Buttons section for normal and red. Silver buttons in the dialogs use the slightly brighter `button v2`.

**Text input** (`1696:118`) is sunken, 48 high. **Input with a button** (`1706:92`) is 55 high with a 55 × 55 raised button joined on the right.

**Search** (`1706:51` sunken, `1696:187` flatter; the first matches the input). A hero title, a 55 high search field, then "filter by" and a row of chips. The row blurs out at its right edge when it overflows. Its panel has a faint white glow at the top.

**Filter chip** (`1696:198`), 36 high, 16 px icon, 8 gap, DM Mono. No selected state is designed.

**Checkbox, radio** (`1777:67` dark, `1732:96` light), 20 × 20, sunken when off, blue when on. Label 12 to the right.

**Switch** (`1743:198` off, `1743:192` on, which is an orange test; the panels use blue and green), 56 × 32 with a 24 knob, 4 from the edge. It moves over 0.5 s with an ease that starts fast and settles slowly.

**Slider** (`1777:77`): 8 high rail, 16 × 24 thumb, blue or green fill.

**Dialog** (`1741:54` light, `1741:82` dark), 420 wide, 24/20 padding, gap 16: title, text, 2 px engraved divider, content, divider, button. **Large dialog** (`1741:109`): corner 24, gap 20, a slight gradient, a big number and two buttons.

**Icons:** outline, 16 × 16, 1.33 stroke, white at 80% in dark mode. The page uses Tabler `file`, `library-photo`, `video`, `headphones` and Material `round-computer`. Tabler is the natural set to continue with. The arrow in the send button and the cover's four-point star are custom; their paths are in the layer dump (styles 70 and 4).

**Not part of the kit:** "image 1" (`1731:47`) is a picture of macOS-style controls used as inspiration. The blue mesh gradient behind the controls is a backdrop.

## How the CSS differs from Figma

- Figma builds buttons from stacked hard light, colour and linear dodge layers, which CSS cannot copy exactly. The gradients in `ubi.css` were **measured from the rendered picture** instead. This is also cheaper to draw.
- Background blur (19.9) is left out: it is invisible on flat backgrounds and slow on weak devices.
- Very faint side shadows are left out.

## Gaps, and what fills them

These are not in Figma. The ones marked "ours" are already in `ubi.css` and can be changed freely.

| Gap | For now |
|---|---|
| Hover, pressed, disabled and keyboard focus | Ours: brighter, darker, 45% opacity, blue outline |
| Light normal button | Based on the light grey experiment `1738:132` |
| Light inputs and chips (the light panel is empty) | Ours |
| Input error, multi-line input, dropdown | To design |
| Tabs, navigation, tables, lists, badges, avatars, tooltips, menus, alerts, empty states | To design, using the screens you choose as reference |
| Code, diffs, file tree | To design |
| Small button for dense places | To design. 42 high is large for a toolbar or a diff |

## Readability problems to decide on

Normal text should have a contrast of at least 4.5:1.

| Where | Contrast | Suggestion |
|---|---|---|
| White on the green button | 1.7 | Dark text, 9.6. Already done in `ubi.css` |
| Secondary text, light | 2.6 | Use about 65% opacity for text that matters |
| White on the red button | 3.2 (2.5 at the kit's 80%) | Full white is in `ubi.css`; a darker red would fix it |
| White on the blue button | 4.0 light, 3.3 dark (2.3 for the kit's flat blue at 80%) | Same |
| Secondary text, dark | 4.35 | Almost enough |
| Light orange, yellow, green, blue, red as text | 2.9 to 3.8 | Use for icons and dots, not small text |

## Using it in Outcast

- **Fonts:** serve them from the Cast, never from Google or another site. The page security policy in `internal/httpd/httpd.go` blocks all fonts today, so it needs `font-src 'self'`. Check each font's licence when adding it. Ship Inter as one variable WOFF2 file; add DM Mono only if chips or code use it; skip Redaction unless a page has a hero title.
- **No inline styles** outside the diff page; the same policy blocks them. A slider's `--value` must be set from a script.
- **Light and dark** both come from `light-dark()`, so one stylesheet covers both and follows the system setting. It needs browsers from 2024 or later.
- **Weak servers:** this is plain CSS with no images, so the server only sends one small file that browsers then keep.
- **File tree** (`@pierre/trees`): theme it with its `--trees-*-override` variables: background `--bg`, text `--text`, accent `--blue`, and the git colours from green, yellow and red.
- **Dense pages:** use the moulded look for controls only. Keep file lists, diffs and comments flat, or a review page with hundreds of rows becomes noisy.
