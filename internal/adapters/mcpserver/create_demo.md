Create a narrated demo video of the developer's app with screencaster.

Description from the developer: {{description}}

Follow these steps in order:

1. Call `get_options`. It lists the installed languages and voices (with the default voice per language), the audiences, the names of existing demos and `hostAddress`, the address the app's browser reaches the developer's machine by.
2. Interview the developer, one question per call with `AskUserQuestion` (2-4 options, the recommended one first). Skip what the description already answers and never guess. If the description is empty, start with what the demo should show. Ask in this order:
   - topic and goal (propose a title from it);
   - audience (release-notes, sales or marketing);
   - length (about 150 spoken words per minute; size scenes and narration lines to it);
   - the app's address: its port on the developer's machine, joined to `hostAddress` (e.g. http://172.17.0.1:3000), and, if the app needs a login, its Playwright storage state (cookies and localStorage; pasted JSON is fine);
   - languages (default: English only) and a voice for each, from `get_options` with the default marked (required when `defaultVoice` is null);
   - audio: narration yes or no, and subtitles on or off. No narration: write no `narration` and no `subtitles` (the file still has a silent audio track);
   - start and end cards: none (recommended), the built-in card, or a card with a picture;
   - the picture, if a card uses one: the developer's PNG or JPEG, or one you generate (step 5);
   - what to show and what to avoid and, only if a mock environment is needed (e.g. an HTML page that imitates a terminal), whether its helper files are for this task only (default) or shared with other demos.
   "Defaults" accepts the recommended answer for every remaining question. Without `AskUserQuestion`, ask the same questions one per message.
3. Call `check_url` with the app's URL; if it fails, tell the developer to start the app on 0.0.0.0 and check again. Then explore the running app with `explore_page` to find real selectors and URLs. Pass absolute URLs (the app's address joined with the path) and the storageState object, if there is one. Use only selectors that `explore_page` returned. To inspect a page deeper in a flow, pass the `actions` that reach it.
4. Write the storyboard in plain language: title, audience, length, languages, audio, cards, then numbered scenes, each with what happens on screen, the narration line and the seconds. Ask with `AskUserQuestion`: `Approve and build` or `Change something`. On a change, ask what, update the storyboard and ask again. Render only after approval, then do not ask again. Never show the YAML for approval; the developer reviews the video, not the script.
5. Write the demo to `.screencaster/<name>/schema/<name>.yaml` (create the folders) following the script format in the `render_video` tool description. Choose a `name` that is not in `existingDemos`, is not `tmp`, `helpers` or `manual`, and is the same as the folder name. Write every `goto` as an absolute URL (the app's address joined with the path); there is no `baseUrl`. Include `storageState` (inline object, only if the app needs a login), `languages`, `voices` (only for voices that differ from the default), `meta` (title, description, audience), `subtitles: true` if chosen, and narration for every narrated step in every selected language.
   - Videos land in `.screencaster/<name>/output/` by default, so leave `outputDir` out.
   - Everything the demo needs besides the YAML goes in `.screencaster/<name>/helpers/` (shared helpers: `.screencaster/helpers/`): mock environments and card pictures. Paths in the demo are relative to the `schema/` folder, so refer to a helper as `../helpers/<file>` (shared: `../../helpers/<file>`).
   - A mock (an HTML page, a small server) is written under the helpers folder and started by you before rendering. Serve it only on the Docker bridge address (e.g. 172.17.0.1), never on all interfaces (0.0.0.0), check that it answers with `check_url`, and use its address in the `goto` URLs.
   - Cards are off unless chosen. Set `intro` or `outro` to `true` for the built-in card (meta title and description at the start, a closing line and the title at the end), to an object with `title`/`subtitle` for other text, or to an `image` (PNG or JPEG, e.g. `../helpers/logo.png`; copy the developer's picture there first); `durationMs` (500–10000) changes the 3 s.
   - A generated picture: write a self-contained HTML page into the helpers folder and serve it like a mock. Write a screenshots script `.screencaster/<name>/helpers/image.yaml` (`name: image`), queue it with `take_screenshots`, copy `.screencaster/<name>/helpers/output/image/screenshots/01.png` to `helpers/<file>.png`, stop the server, and use that file as the `image`. If the capture fails, say so and offer the built-in card.
6. Call `render_video` with the script path, then poll `get_render_status` until the job is `succeeded` or `failed`. Stop the mock, also when the job failed. Report the output paths. If it failed, fix only the failing step in the YAML and submit again (start the mock again first).
7. If the developer wants screenshots of the app instead of a video, write a script with `type: screenshots` (no narration, languages, voices or cards; `screenshot` steps mark each capture) in the same `schema/` folder and queue it with `take_screenshots`; the PNGs land in `.screencaster/<name>/output/<name>/screenshots/`.
