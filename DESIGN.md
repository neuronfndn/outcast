# Outcast design

Outcast's look comes from **Universal Basic Interface 1.0 (UBI)**, a UI kit in Figma by Neuron. This file and `docs/design/` hold everything from it, so **don't call Figma for anything on that page**. Call it again only if the page itself changes.

Status: the repo pages use it, see [The repo pages](#the-repo-pages). So do the settings pages, see [Settings](#settings), the [profile pages](#profiles), [organizations](#organizations) and [Home](#home).

## Where things are

| File | What it is |
|---|---|
| [internal/httpd/static/ubi.css](internal/httpd/static/ubi.css) | The kit as CSS, light and dark. The source of truth for values. |
| [internal/httpd/static/style.css](internal/httpd/static/style.css) | The pages of Outcast on top of the kit. |
| [internal/httpd/static/themes.css](internal/httpd/static/themes.css) | The themes besides UBI. Only loaded for people who chose one. |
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

## Themes

People choose one under Appearance in their settings, and only they see it. Visitors always get UBI. Every theme has light and dark, and keeps the accent of the Cast.

| Theme | What it is |
|---|---|
| **UBI** | The default, and what the rest of this file describes. |
| **UBI Flat** | The same shapes, sizes and colours, with one flat colour per thing. No gradients, shadows or shine. Thin lines mark the edges of fields, cards and dialogs. |
| **Mono** | Like a terminal: flat, all text in Geist Mono, and corners at a quarter of their size. |

- A theme is a class on `<html>`: `theme-flat`, `theme-mono`. UBI has none.
- Write new things for UBI first. Use `--sans`, `--mono` and the colour variables, and write corners as `calc(12px * var(--round))`, so that themes reach them.
- Anything new with a gradient or a shadow for depth needs a flat version in `themes.css`.
- Mono is wider than Inter. Check that labels still fit in it, on a phone too.

## Type

Inter for everything, with Geist Mono for code and small labels (the Figma file has DM Mono) and Redaction for one-off hero titles.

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
| Search placeholder | 400 | 16 / 140%, mono, lowercase | -2% | |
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

**Full or quiet?** A full button is for the one main action of a page or section and for what submits a form or dialog. Everything else is `.btn-flat`: an icon and words, with a background only under the pointer. That covers adding, editing, removing, copying, downloading and links to settings. `actionIcon` picks the icon, so the same word always gets the same one. Removing is quiet too: the dialog it opens has the red button.

In a dialog a single button fills the width; two share it with a gap of 8. The "experiments" area also has orange, yellow and purple buttons and earlier versions of the others. The CSS follows the control panels (effect style `button v5`) for black, silver, blue and green, and the Buttons section for normal and red. Silver buttons in the dialogs use the slightly brighter `button v2`.

**Text input** (`1696:118`) is sunken, 48 high. **Input with a button** (`1706:92`) is 55 high with a 55 × 55 raised button joined on the right.

**Search** (`1706:51` sunken, `1696:187` flatter; the first matches the input). A hero title, a 55 high search field, then "filter by" and a row of chips. The row blurs out at its right edge when it overflows. Its panel has a faint white glow at the top.

**Filter chip** (`1696:198`), 36 high, 16 px icon, 8 gap, mono. No selected state is designed.

**Checkbox, radio** (`1777:67` dark, `1732:96` light), 20 × 20, sunken when off, blue when on. Label 12 to the right.

**Switch** (`1743:198` off, `1743:192` on, which is an orange test; the panels use blue and green), 56 × 32 with a 24 knob, 4 from the edge. It moves over 0.5 s with an ease that starts fast and settles slowly.

**Slider** (`1777:77`): 8 high rail, 16 × 24 thumb, blue or green fill.

**Dialog** (`1741:54` light, `1741:82` dark), 420 wide, 24/20 padding, gap 16: title, text, 2 px engraved divider, content, divider, button. **Large dialog** (`1741:109`): corner 24, gap 20, a slight gradient, a big number and two buttons.

**Icons:** outline, 16 × 16, 1.33 stroke, white at 80% in dark mode. The page uses Tabler `file`, `library-photo`, `video`, `headphones` and Material `round-computer`. Tabler is the natural set to continue with. The arrow in the send button and the cover's four-point star are custom; their paths are in the layer dump (styles 70 and 4).

**Not part of the kit:** "image 1" (`1731:47`) is a picture of macOS-style controls used as inspiration. The blue mesh gradient behind the controls is a backdrop.

## Motion

Only CSS, at the end of `style.css`, and none of it for people who ask for less motion. It is short (up to .25 s, `--ease`) and answers what someone does; nothing moves by itself.

- Between pages: a quick fade, while the line under the current tab glides to the next one. Browsers without view transitions just show the page.
- Buttons give a little when pressed. Menus and dialogs grow out of where they open. Checkboxes pop.
- The star in the top bar turns when you point at it.
- **The one long one:** "Link account" in Settings grows out of its place until it fills the window, in .7 s. It turns dark on the way, and its edges fade out softly instead of being sharp. The linking page fades in where it was (`.grow`, `page.js`). Keep it the only one.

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
| Input error, multi-line input | To design |
| Tabs, menus, lists, state tags, switch (Preview / Code / Blame), choices, avatars | Ours, in `style.css`: `.tabs`, `.menu`, `.list`, `.tag`, `.segments`, `.option`, `.avatar` |
| Code, file list | Ours, flat: `.source`, `.files` |
| Small button for dense places | Ours: `.btn-small`, 34 high, corner 12 |
| Tooltips, alerts | To design |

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

## Home

- **Greeting:** one line that fits the time of day where the visitor is, and sometimes the day or an empty list. It stays the same for a few hours. Without a script it says hello and nothing else. The lines are in `internal/home/greet.go`.
- **Active repos:** up to seven names in a row that scrolls sideways on phones, then "All repos". They belong to the person or an organization they are in, and had a push or a change to a push request in the last 90 days.
- **Bookmarks:** a second row with the six newest and "All bookmarks", only for people who have some.
- **Notices** about the account fold into one line, so that they never push the work down. A single one is open.
- **Push requests** come first, as cards: why it is here, the repo and number, then the title. Reasons, the most urgent first: Review requested, Assigned to, Mentioned in, Opened. One card per push request, with its most urgent reason. A third line only appears when it is ready, stuck or needs changes.
- **Timeline:** a pinned announcement, then everything by time. Announcements from admins and notes from the Outcast team are in boxes, because someone wrote them; what people did is one line, joined per person, repo and day. It covers repos the viewer has access to and people they follow or vouch for. It does not show their own work. "Following" beside the heading leads to the list, where each can be taken off.
- **Notes from the Outcast team** are files in `internal/home/notes` that ship with a release. A Cast never asks another server for them.
- **Visitors without an account** see the name of the Cast, a line or two from its admin, Sign in, public repos and verified organizations.
- No suggestions, no trends, no endless scrolling.

## The repo pages

The layout follows GitCafe's repo page, in the kit's colours and controls.

- **Top bar:** star (home), `owner / repo`, tabs, then the bookmark button, Fork, Clone (the black or silver main button) and the picture of the person, which opens the account menu. Every page has this bar; those without tabs show the name of the Cast. There is no sidebar: we tried one, and it only stood between people and the page.
- **Bookmarks** are Outcast's answer to stars. The button before Fork saves a repo for later, and its icon is filled while it is saved. They are private: there is no count, and neither the owner nor an admin can see who has one. Recommending something in public is what the showcase is for. A repo that someone can no longer see leaves their list without a word.
- **Tabs, in this order:** Code, Branches, Push Requests, Stacks, Settings. Settings only shows for people who can change them. There are no tabs for things Outcast does not have.
- **Push request** is Outcast's name for a pull request, everywhere people read it. Addresses (`/pulls`), code and stored data keep the common name.
- **Code** fills the window: a slim row with the branch menu, the newest commit of that branch on one line (picture, username, subject) and Commits, the file list on the left, the file or README on the right. The two sides scroll separately. Files switch between Code and Blame, and Markdown also has Preview. Blame groups lines by the commit that last changed them, newest text on the right, commit on the left.
- **Other tabs** are one centred column, 1040 wide.
- **Lists** of branches, commits, push requests and advisories are all the same card of rows: icon, title, one quiet line below, then what one can do. Titles are dark, not blue.
- **Branches** has the default one on top and the rest newest first, each with its last commit. A row leads to its open push request or offers to make one.
- **Commits** are grouped by day. A commit page has the whole message, who and when, its parents, and the diff. It only opens for commits that a branch or tag still has, because one that was force-pushed away may hold a mistake; commits of a push request open from there.
- **The list of push requests** has the picture of the author on the left and where it stands on the right: review, comments, checks, each in its own column. Only "Your review" is blue. Filters sit in one row with the search. The target branch shows only when it is not the default one. From Tangled there are no reviews and checks, so nothing stands there.
- **Changes of a push request:** one slim line on top stays in view, with the revision, what is outdated, the size and how many files are viewed. A viewed file folds to its header. In the file list a tick means viewed and a blue dot means comments.
- **Push requests and advisories** read the same way: posts on the left, facts on the right (stack, reviews and revisions, or severity and versions). What people wrote is in a box; what merely happened is one line with an icon. A status box says what is left before merging or publishing. The comment box at the end has two buttons, on the right: Close (or Reopen, Withdraw) and Comment. Closing also posts what is in the box. Reviewing is a dialog behind the Review button in the header, on both tabs. Merging is one split button (`.split`): the arrow opens the three ways to merge, and the button says which one is chosen. On phones the facts follow the posts.
- **Asking people:** who can write may assign people who can write, and ask anyone with access to the repo for a review. Reviewing takes the request away. `@name` in the text leads to a profile and puts the push request on that Home, if they can see it.
- **Editing and deleting** open dialogs. Quiet actions are an icon and words without a background (`.btn-flat`).
- **Times** are in words ("2 hours ago"); hovering shows the exact time.
- **Phones:** the tabs get their own row that scrolls sideways. The file list sits above the README; an opened file or folder shows only itself. Lists put the state below the title. Changes have no file list there, and of the slim line only the progress stays.
- **Everything works without JavaScript.** Scripts only colour code, copy addresses, close menus and remember the scroll position of the file list.

### Other Casts

- **Repos and people from other Casts** use the same pages as local ones, at `/sam@cast.example.com/kelp`. After the short name comes a small badge with the star and the host, so that nobody passes for a person here. Chips on the home page have only the star. Where no badge fits, as in titles and labels, it is “sam on cast.example.com”. Addresses and forms keep the full name. What cannot be done from here is left out instead of greyed out: merging, asking for reviews, Report, Distrust. Where local repos have Watch, they have Follow, because their news goes to the home page. News of a push request that someone takes part in goes to the inbox like any other.
- **People from other Casts in a local repo** look like anyone else, with the badge after their name. Their review says approved, and the box above the merge button does not count it. In the settings of a repo, Other Casts has one switch and the list of who is blocked.
- **The globe button** in the bar opens the same thing on its own Cast. On phones it is only the icon.
- **In lists** they stand among local ones, not in a section of their own. Vouches are the exception: "From other Casts" comes below the local ones and is not in the number, since anyone can run a Cast full of invented people. The person can hide each one.

### Tangled

- **The same pages again**, at `/sam.example.com@tangled/kelp`. The badge has the sheep of Tangled and the word Tangled, and the name is only the handle. A repo has Code, Branches and Push Requests, drawn with the same templates as here; what Outcast cannot show has a link to Tangled.
- **A star instead of the bookmark**, filled when it is yours. A bookmark is private and a star is public, so they never share an icon. Starred repos stand among the bookmarks.
- **Asking late:** Follow, Vouch and the star are there from the start. Without permission they lead to `/-/connect`, and Done leads back to where the person was.
- **Taking part asks separately**, with "Take part from here" where the comment box would be, because it allows more than following does. Reviews and replies are missing there, not disabled: Tangled has none.
- **A fork here comes first** for a push request there, as with other Casts. The form says once, above its button, that everything is public there and that a second fork goes into the account. Stacks are missing, because Tangled has none.
- **What did not reach Tangled** shows at the top of the push request, with the reason and "Send them again". It is the only sign of the copying in between.
- **Public things say so**, in the dialog for a vouch and in the hint of the other buttons.
- **Search** has Tangled as a third choice beside Repos and People. It has no number, because nothing is sent there before someone chooses it.

### Search

A sunken field 55 high with the button beside it, then the results in cards. The magnifier in the bar of every page finds repos and people; the one beside the branch picker finds files and code of one branch. A line in the results leads to that line of the file, with its number marked.

### Inbox

A bell in the bar with a blue count, up to 9+. The page is one list of sentences, "bob approved Waves (#1)", with Unread and All. One row stands for one push request, however much happens in it, and opening it reads it. Watch is beside the branch picker, Mute at the end of the column of a push request. Mails say what happened and where, never what someone wrote.

### Code owners

Nothing to set up on a page: the file is the setting. The timeline says "bob owns some of this code and was asked for a review", without a name in front, because nobody did the asking.

### Passwords and keys

Three cards in the settings of a repo: Warn, Block, Off. The rest happens in the terminal of whoever pushes. A message names the kind, the file, the line and the commit, and never shows the key. Only what is certainly a key can block, a guess always just warns. `git push -o allow-secrets` lets a person through, but not a bot.

### Restacking

Push requests that build on the branch of another go along when it merges: "Move #2 and #3 along with it" above the merge button, checked. It is a choice because everything aimed at a long-lived branch would move too. What does not fit stays as it was, with a warning that says why. The merge box offers the same later: "tide was merged into main" with "Move this onto main", and for a stack "main has newer commits" with "Restack". Both only show if they would do something, and only to people who can write.

### Private fixes

"Start a private fix" stays on the page of the report. There it shows how to push the fix, then its commits, then "Merge into main", which says that the commits become readable. Afterwards the merged commit is filled in under "Fixed by commit". That it is a private fork underneath is not worth a word: a real branch would be readable by everyone who can read the repo. When the branch needs approvals, the page says so and shows how to push the fix for a push request instead of a button that would be refused.

### Alerts about packages

The Security tab of a repo starts with "Problems in what this uses", for people who can write there. A row has the title, the package with its version and file, and what to update to. Dismissed ones fold away under a line that counts them. The badge on the tab counts alerts and open reports together. New ones land in the inbox.

An advisory only counts if there is a reason to trust it, because anyone can publish one about any package: the same owner, a verified account, someone an owner vouches for, or a Go package that is that very repo.

### Releases and tags

One page with two segments, reached from beside the branch picker and not from a tab. Making a release has two buttons: Publish, and one that saves a draft, because files go onto a release that exists. A draft opens its form instead of a page. Source code comes last in the downloads, after what people attached. Attached files only ever download, whatever they are.

## Settings

Repo and account settings share one layout (`internal/httpd/ui/settings.templ`).

- A menu on the left that follows the scroll position; on phones it is a row on top.
- **Little grey text.** A title, label or placeholder says it. A grey line stays only if it warns, prevents a mistake or is data, such as a date.
- Each section is a title and a card (`.group`) with one thing per row (`.setting-row`): icon, name, small grey details, action on the right.
- Adding something opens the kit's dialog. So does removing, which always asks first and says what stops working.
- Choices with consequences are `.option` cards with an explanation, not dropdowns.
- Times read like "2 hours ago"; after 30 days they are dates.
- Dialogs are `popover` elements, so they need no script. Scripts only grey out Save until something changed and mark the current menu entry.
- **Machines** come before access tokens: one row for each computer that is signed in, with a laptop icon and "Sign out".

### The front page for visitors

A centred welcome without a bar: the logo large in a soft glow, the name of the Cast, what its admin wrote about it (or one plain line), one Sign in button and how to join. Public repos and organizations follow below. With nothing public, the welcome stands in the middle of the window.

### Around signing in

- Signing in, signing up, recovery, codes, secrets shown once, machines and problems are one narrow column in the middle (`.door`): title, one line of explanation, fields over the full width, one black button.
- Codes and links stand in a card with a copy button. The way on is "I saved them", never a small link.

### Making things

The + beside the account picture is on every page: new repo, import, new organization, and an invite for people who may make them. Only what someone may do is listed. Its dialogs, `new-org` and `add-invite`, are part of the bar, so any button can open them.

New repo and import share one layout, `.new-repo` in a `.column`: a group for owner, name and description, then who can see it. The owner is only there when there is a choice. New repo has a second group, "Start with", for the README, .gitignore and license. All three are off, since many people push something they already have; picking any makes the first commit, on `main`. The lists and their texts are in `internal/starter`.

### Linking an account

`/-/connect` fills the window, has no bar and is **always dark**, whatever the reader prefers (`Page.Dark`). It keeps their theme otherwise. On top are the logo of the Cast and the Bluesky butterfly, both white, then one narrow centred column (`.link-body`):

1. "Link your Bluesky account to your Outcast profile", the username, Connect, and what linking means in small print. Mistakes show under the field.
2. The provider's own page, where people approve it.
3. "Linking accounts…" over the picture, name and username. The words fade into "Accounts linked" and Done appears below, while the person stays where they are. Without scripts there is a Continue button instead.

When someone comes from a button for Tangled, step 1 says "Link your account to use Tangled from Outcast". Someone who has linked already sees "Follow, star and vouch on Tangled" with their picture and one button, Allow. In the settings this is a row of its own below the account, with Allow or Disallow.

### Going back

A page below another one starts with a quiet button with an arrow and the name of the page above, `goBack`. Never a bare link.

### Choosing a file

Never the browser's own file button. `.drop` is one dashed area to click or drop on, with the real input lying over it. It shows the name of the file, and a picture the way it will be cut: round for people and bots, square for organizations and the logo.

### Signing a machine in

- `/-/oauth/authorize` and `/-/device` show one card (`machines.templ`): the name of the machine, where it asks from, the account, and what it may do. The name comes from the program, so the text says so.
- Two equal buttons, "Refuse" and "Sign it in". The page for codes starts with a warning in the warning color.

## Admin pages

They look like Settings: a menu on the left (a row that scrolls sideways on phones) and cards of rows on the right.

- **Lists stay calm.** A row in Users has a name, tags and Manage. Everything an admin can do to someone is on the page of that user.
- **Anything that takes something away asks first**, in a dialog that says what happens.
- **The audit log reads as sentences**, with the stored name of the action next to it.
- Admins see that a private repo exists and how large it is, and cannot open it.
- **The menu is in groups:** Overview, Moderation, People, Content, Settings, System. On phones it is one row without the group names. The number beside Reports is what waits.
- **Reports:** a card holds what was reported, who did, their words, a copy of the text as it was, and the verdicts. Dismiss comes first. Every verdict but Dismiss can be undone from Handled. Whoever reported gets a thank-you that does not say what was decided.
- **Report** is a quiet text button: beside Vouch on profiles, in the bar under a repo's name, and on each comment. It is never red.
- **Moderators** see Reports and nothing else, and cannot act on staff. The other pages do not exist for them.
- **Lists have one line for search and a filter,** which work without a script.
- **Updates** starts with one row for how things stand: a new version with what is new and the Update button, the newest one already, or a warning. Below it are the version that runs and how the last update went. Without the helper the button gives way to the one command that installs it. Admins also get a notice on Home, never a banner.
- **Branding** is one logo and one of seven accents. Each accent has a colour for fills and a darker or lighter one for links, which keeps at least 5:1 on the page. Buttons stay black and white.
- **Features** turned off disappear from the pages. What was made before stays.
- **Backups** hold everything: the database, all repos and the SSH host key. The page says where they are, that they belong on another machine too, and how to go back to one. They cannot be downloaded, as they hold email addresses and private repos.

## Profiles

The content follows Tangled's profile page, in the frame of the repo pages: the same top bar and flat tabs, no tab joined to a card (`internal/httpd/ui/profile.templ`).

- **Tabs:** Overview, Repos and Vouches. "Your repos" in the menu leads to the Repos tab, which shows its owner a second list, "Shared with you". Stars and numbers of followers get no place.
- **Top:** round picture (128), name, pronouns, bio, then a grey row with place, links and join date. Without a picture, the first letter of the name.
- **Showcase**, two cards in a row and up to 6: repos, merged push requests, CVEs and links. All use `.repo-card`; only the icon and the last line differ. Outcast can prove the first two. The others always show the address they lead to, and never a severity score or a checkmark. Without a showcase, the 4 newest repos stand there as "Recent repos".
- **Edit showcase** is one button on the right of the heading. It opens `?edit=showcase`, where cards get arrows and a cross, a dashed card adds things, and "Done" goes back. Outside of it, cards have no buttons. Changes save at once and need no script.
- **Activity:** six months side by side, this month wider, with words. The height of a label is its number on a logarithmic scale; labels keep 40 apart. One grey line follows each kind of work. The icon and number carry the meaning, so it needs no colour. Phones get the last three months. Screen readers get a table.
- **Only what the viewer may see** is shown or counted, the activity numbers included.
- **Private work** is left out unless its owner turns it on in the settings. Then it gets a fourth line with a lock and one number a month, such as "12 private". It never tells repos or kinds of work apart. The owner sees their own work in full, with a note below the chart.
- **Checkmarks** stand right after a name on profiles, in the bar of a repo and on push requests. An outline means that 10 or more active people vouch for someone; a filled one, black or white by theme, means that an admin verified them and replaces the outline. Hovering says which. Organizations that an admin verified get the same filled one; their square picture tells them apart. Pronouns cannot contain a checkmark, as they stand beside the name.
- **Vouch** takes the place of "Edit profile" on other people's profiles. The number is in the **Vouches** tab of the profile. Who vouches is public to people with an account; others only see the number. Those who vouch are rows in a card.
- **Follow** stands beside Vouch as a button with a bell. Only the follower knows, and no number is shown anywhere.
- **Distrust** is a quiet button beside Vouch, and nobody can have both. It is not public: only the one who says it and the people who vouch for them see it, as a red **Distrusted** label (`.distrust-tag`) after the name on profiles, push requests and advisories, and as a red icon after the owner in the bar of a repo. Hovering names who said it; the Vouches tab lists them. The person is not told, no number is shown anywhere, and it changes nothing about what they may do or their checkmark. That way, a crowd of new accounts cannot shame anyone.
- **Editing** is the first section of the account settings. Links are four separate boxes.
- **Links** to a person on a known site show its logo in the text colour and their name there. Other links show a link icon and the address without `https://`, `www.` and anything after `?`. Logos are in `internal/httpd/ui/logos.go`, from Simple Icons (CC0).
- **Language dots** are the one place with many colours. The name always stands beside the dot.

### Organizations

An organization has the same page as a person, with these differences (`internal/httpd/ui/orgs.templ`):

- Its picture is **square** with soft corners (`.avatar.is-org`); people are always round.
- People take the place of the activity chart. Visitors without an account do not see them, and nobody sees open invitations.
- Its settings are a page of their own, `/-/orgs/<name>/settings`, in the layout of the other settings. Joining, leaving and making one are in the account settings.
- **Verified** ones get the filled checkmark, 12 places in the showcase, 4 times the default limits, and may confirm people. Members choose in the account settings whether their profile says "Member of". None of it changes who may do what.
- **Affiliates** are people whom a verified organization confirms as its own, with a title such as "Maintainer" if it likes. The person has to agree, either side can end it, and it gives no access. The small square picture of the organization stands after the checkmark on profiles, push requests and advisories, and hovering says what it means. Someone with several chooses which one stands there; the profile lists them all in words. The bar of a repo leaves it out, for lack of room. Titles cannot contain a checkmark and never change after someone agreed to them. As with the organization itself, all this shows only once it has a public repo.
- Vouches of its own people do not count.

## Bots

- A small outlined **Bot** label (`.bot-tag`) stands where people have their checkmark, everywhere a name has one. The profile says "Run by" its owner, and has no showcase, vouches or repos.
- They are made and listed under "Bots" in the settings of a person or an organization. The page of a bot has its profile, how to use it with Git, and "Delete".
- One switch in the repo settings lets bots change the default branch. It is off at first.

## Outport

- Settings has a section "Outport" with three rows: download a pod, the command for automatic ones, and "Land a pod".
- The landing page is a plain list of switches for the profile, and one row per repo with a checkbox, name, owner and access. Everything is chosen at first.
- People from another Cast show as their name and a quiet "from cast.example.com" (`.from`), without a link or picture. Its tooltip says whether that Cast confirmed the pod.

## Forks and imports

- **Fork** is in the bar of every repo. The fork shows a small fork icon behind its name that leads to the original, but only to people who can see the original.
- A fork or import exists at once and fills in the background. Its page says so and reloads by itself; if it fails, it says why and offers to try again.
- **Contributing without write access:** "New push request" is there for everyone with an account. It lists the forks they can push to, or tells them to make one.
- A push request from a fork shows the full `owner/repo:branch`. If the reader cannot see the fork, it says that instead of naming it.
- **Import it** is a link under "New repo". It takes public `https` addresses only, and never asks for a password.

## Protected branches

- Set per branch in the repo settings, with a number of approvals, names of checks, or both. Nobody can push to such a branch directly, owners included; an owner can take the rule away.
- Approvals count from people who can write, for the current code only. The author's and the last pusher's do not. The rule never asks for more approvals than there are other people who can write, so someone who works alone can merge their own push requests. One open "request changes" from someone who can write blocks the merge.
- The push request page says how many approvals it has and needs. The merge buttons are gone until it has them. In a stack, everything below needs them too.
- **Checks** are one line of the merge box, with a list under it: icon, name, what it said, who reported it, and a tag for required ones. Elsewhere they are only an icon with a label for screen readers: in the list of push requests and beside the newest commit.

## Webhooks

- A section of the repo settings with one row each: the host, what it hears, and a tag when it is failing or paused. The secret is shown once.
- Each has a page with its settings and a list of what was sent. "Send again" is on the page of a delivery, not on every row.

## Security advisories

- **Security** is a tab of every repo, before Settings. People who can write see the number of open reports in it.
- A report is private: only its reporter and people who can write to the repo see it. To everyone else it does not exist.
- **Severity** comes from CVSS. The form asks the eight questions of version 3.1, with the score beside them as people answer. They can also paste a 3.1 or 4.0 vector, or choose a severity without a score. The server does all the math. High and critical are red, moderate is orange, and the score stands behind the word: "High 7.5".
- **Start a private fix** makes a private fork that belongs to whoever starts it, never to an organization, because everyone who can read an organization's repos would see it there.
- **What is affected** is a list of kind, name, affected versions and patched version, in a table above the text. The form starts with one row and has "Add another". Versions are written `>= 1.2, < 1.4`; only "Something else" takes free words.
- Owners publish. The discussion stays private, and the reporter is named only if they wanted that. A published advisory can be withdrawn but not hidden.
- Published ones have a file in the OSV format for scanners. Their IDs start with `x_outcast-`, which the format reserves for databases that osv.dev does not collect.
- Notices never say what a report is about.

## Using it in Outcast

- **Fonts:** serve them from the Cast, never from Google or another site. Inter and Geist Mono are in `internal/httpd/static/fonts` (SIL Open Font License); browsers load the Latin files (48 and 23 kB), Geist Mono only on pages with code, and the others only for letters outside them. Check each font's licence when adding it. Skip Redaction unless a page has a hero title.
- **No inline styles** outside the diff and file pages; the page security policy in `internal/httpd/httpd.go` blocks them. A slider's `--value` must be set from a script.
- **Light and dark** both come from `light-dark()`, so one stylesheet covers both and follows the system setting. It needs browsers from 2024 or later.
- **Weak servers:** this is plain CSS with no images, so the server only sends one small file that browsers then keep.
- **File tree** (`@pierre/trees`): theme it with its `--trees-*-override` variables: background `--bg`, text `--text`, accent `--blue`, and the git colours from green, yellow and red.
- **Dense pages:** use the moulded look for controls only. Keep file lists, diffs and comments flat, or a review page with hundreds of rows becomes noisy.
