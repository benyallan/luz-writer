# Development telemetry (SCAD article)

Short log of each batch of merges, kept as raw data for the academic article on building Luz Writer
with SCAD. Newest batch first. Update it at the end of every batch, in a few lines.

**How the numbers are obtained**
- PRs, times, lines and review verdicts come from GitHub. Times are UTC.
- "Approved first time" counts code PRs whose first review by the `scad-reviewer` agent was `APPROVE`.
- Tokens are measured, not estimated: the sum of the `usage` fields in the local Claude Code logs
  between the batch's start and end, each API call counted once. They cover the main agent and its
  subagents (mostly reviewers), including planning and conversation, so they cannot be split by PR.
- *Output* is text generated; *cache write* and *cache read* are context sent to the model. Cache reads
  repeat the same context on every call, so never add them to the other columns as if they were new text.
- Human effort is the number of prompts the project owner wrote. Their reading and thinking time is not
  recorded.

## Template

```markdown
### Batch N: YYYY-MM-DD, short theme
- **PRs:** #a to #b (n code, n contract/ADR; +added / -deleted lines)
- **Cards closed:** LW-...
- **Decisions:** D-xx, ADR-xxxx (one line each)
- **Challenges and reviews:** x of y approved first time; what was rejected or escalated, and why
- **Effort:** wall-clock time; human prompts; API calls; tokens (output / cache write / cache read)
- **Not verified:** what no one has tested yet
```

## Batches

### Batch 93: 2027-01-01 (20:36 to 21:05), what a plugin can do with a project
- **PRs:** #432 and #433 (code; +633 and +773/-29), merged by the reviewer; #431 (telemetry) was merged by the user's decision
- **Cards closed:** LW-068, LW-071; 2 new cards from findings and limits (LW-359, LW-360), both of low priority
- **Challenges and reviews:** LW-068 was approved at once, LW-071 after one round of changes.
  - Major, found by the reviewer in LW-071: with an `exports` folder that is itself a symlink to a place inside the project, a plugin
    could overwrite the manifest. The author had tested symlinks inside the folder, but not the folder itself. The function that
    keeps a path inside the project did its work, as the link did not leave it.
  - Also from that review: an export that ended after a change of project would have been given the directory of the new one.
  - Deliberate faults by the author: 34. 27 were caught at first and 4 after better tests; 2 showed code that was not needed; 1 is not
    caught, as it needs a race. By the reviewer in LW-068: 9, of which 7 were caught; the missing tests are in LW-359.
- **Effort:** about 29 min of wall-clock time; 1 human prompt; 75 API calls since batch 92, the reviewer included; output 109 k / cache
  write 0.94 M / cache read 17.0 M
- **Not verified:** the scripts ran in the real sandbox process, but only in tests. The app does not start plugins until LW-358. macOS
  had not run on the merged LW-071 when this was written

### Batch 92: 2027-01-01 (20:23 to 20:36), the plugins dialog
- **PRs:** #429 (code; +1174), merged by the reviewer; #430 (telemetry) was merged by the user's decision
- **Cards closed:** LW-102; no new card
- **Challenges and reviews:** one round of changes.
  - Major, found by the reviewer: when a plugin asked for more between the question and the answer, the second question forgot the
    first answer, and the two took turns without end. The author's test missed it, as its plugin asked for nothing at first. The
    reviewer used a stand-in that refuses in the way Go does.
  - Also from the review: the second question appeared without the focus, and nothing gave it back after an install.
  - Deliberate faults by the author: 23, 21 caught at first and 2 after better tests. By the reviewer: 9, of which 7 were caught,
    and 6 more in the corrections, all caught.
- **Effort:** about 13 min of wall-clock time, without the writing of the dialog, which is in batch 91; 1 human prompt; 37 API calls
  since batch 91, the reviewer included; output 30 k / cache write 0.35 M / cache read 7.3 M
- **Not verified:** the dialog was seen in a browser with a stand-in for Go. No real plugin can be installed until the app trusts a
  publisher

### Batch 91: 2027-01-01 (20:03 to 20:23), installing and approving plugins
- **PRs:** #428 (code and contracts; +1296) and #427 (telemetry), both merged by the user's decision
- **Cards closed:** LW-081. New: LW-356 (preamble options of plugins in the solver and the exports) and LW-357 (cancel a
  marketplace install; properties that hide each other), the second from the review
- **Challenges and reviews:** no blocking finding; two minor ones went to LW-357.
  - The contract turned a plugin on without saying what the author had agreed to. An update between the question and the answer
    could then get a permission that nobody saw. Decision D-54: the app sends the permissions that were shown, and others are refused.
  - The first full run of the tests failed once in the marketplace client (LW-064): a download that ended while it was given up
    counted as complete. It was a real fault of the code, not of the test, and is corrected.
  - The author found a fault in their own check: an unquoted `|` in a test filter made the command always fail, so every
    deliberate fault was reported as caught. Earlier results of LW-064, LW-070, LW-081, LW-144 and LW-327 were worthless.
    The script now runs the tests without the fault first. All were repeated, and all were caught.
  - Deliberate faults by the author: 16, 13 caught at first and 3 after new tests. By the reviewer: 13, all caught.
- **Effort:** about 20 min of wall-clock time; 3 human prompts; 59 API calls since batch 90, the reviewer included; output 110 k /
  cache write 0.96 M / cache read 12.5 M. The plugins dialog (LW-102, next batch) was written in the same time, while the review ran
- **Not verified:** no real plugin can be installed in the app yet, as no publisher is trusted, and there is no marketplace address
  or license key. The file dialog was not seen in a real window

### Batch 90: 2027-01-01 (19:47 to 20:02), what plugins add to the app, and the marketplace client
- **PRs:** #425 (code; +615) and #426 (code; +371), both merged by the reviewer; #424 (telemetry) was merged by the user's decision
- **Cards closed:** LW-064, LW-070; no new card: five small findings went to LW-081, which will connect both parts
- **Challenges and reviews:** both approved at the first review.
  - LW-064: the signature of a package says who made it, not that it is the one that was asked for. The registry now compares both
    before it installs anything.
  - LW-070: the card and the manifest give two forms of a role name. The manifest was already checked and tested, so it won.
  - The author wrote in both PRs that all tests pass before the full local run had finished: it had hit a time limit and printed
    nothing. The author told the reviewer not to rely on it, and repeated the run, which passed.
  - The merge of #424 was left to a waiting task that did nothing. The author saw this when checking the result, and merged it then.
  - Deliberate faults by the author: 17, 16 caught. The other only makes a refusal come later.
- **Effort:** about 15 min of wall-clock time; 1 human prompt; 31 API calls since batch 89; output 55 k / cache write 0.44 M /
  cache read 9.5 M
- **Not verified:** nothing in the app uses either part yet, and the address of the real marketplace is not decided

### Batch 89: 2027-01-01 (19:27 to 19:46), limits on the memory that a plugin costs
- **PRs:** #423 (code and ADR-0001; +192 / -41), merged by the user's decision; #422 (telemetry) was merged by the user's decision
  before it
- **Cards closed:** LW-354; new: LW-355 (from the review)
- **Challenges and reviews:** approved at the first review, and left to the user because of the ADR.
  - The first run on GitHub failed on two systems, though all tests passed on the author's Linux computer. macOS grants a huge
    request for memory at once, so the call ended before the first measurement: a real gap. On Windows a test was too slow.
  - The author had waited for macOS before the merge, against the usual rule, because the change was mainly for it.
  - The gap was then shown on Linux, with a build without the limit of the system in a group of processes held to 3 GB.
  - One deliberate fault printed nothing. The author had already written in the PR that it was caught, looked again, and
    corrected the text: the system had killed the test for lack of memory.
  - Deliberate faults by the author: 6, all caught by the tests.
- **Effort:** about 20 min of wall-clock time; 2 human prompts; 33 API calls since batch 88; output 41 k / cache write 0.31 M /
  cache read 7.5 M
- **Not verified:** nothing starts a plugin in the app yet, so no limit has been seen with a real one

### Batch 88: 2027-01-01 (18:40 to 19:26), plugins run in a sandbox, each in a process of its own
- **PRs:** #420 (code and ADR-0001; +1095 / -42) and #421 (code, ADR-0001 and references; +1766 / -665), both merged by the user's decision;
  #419 (telemetry) was merged by the user's decision before them
- **Cards closed:** LW-067, LW-353; new: LW-353 (from LW-067) and LW-354 (from the review of LW-353)
- **Decisions:** D-53, each plugin backend has a process of its own (the user chose it over staying inside the app)
- **Challenges and reviews:** #420 had no blocking finding at the first review; #421 was sent back once.
  - LW-067: probes of the JavaScript engine showed that one line of a plugin could end the whole app, and that Go cannot recover
    from it. No limit inside the process helps, so this became a decision for the user instead of a known limit.
  - LW-353: the five findings on #420 were fixed here. The review of #421 found six more: four were fixed, two are in LW-354.
  - All tests passed on the author's computer, also when held to two processors, but the sandbox tests failed twice on GitHub.
    They ran about ten endless loops at once there. They now run one after the other.
  - The author told the user that the memory limit works on Windows, because the tests pass there. The reviewer showed that no
    test there checks the limit. The author corrected this before asking for the merge.
  - Deliberate faults by the author: 46, 44 caught; the two others change only a rare race while closing, and the memory used for an error text.
- **Effort:** about 46 min of wall-clock time; 4 human prompts; 103 API calls since batch 87; output 179 k / cache write 0.91 M /
  cache read 21.6 M
- **Not verified:** the memory limit on Windows; macOS has none. No plugin runs in the app yet.

### Batch 87: 2027-01-01 (18:24 to 18:39), two findings of earlier reviews
- **PRs:** #417 (code; +67 / -8), merged; #418 (code and one line of the IPC contract; +128 / -22), approved by the reviewer and
  waiting for the user when this was written; #416 (telemetry) was merged by the user's decision before it
- **Cards closed:** LW-352; LW-348 closes with #418; no new card
- **Challenges and reviews:** both passed the first review.
  - LW-352 came from the review of LW-350, one batch before: that fix removed a wrong message, but left the author with a number.
  - LW-348: the reviewer showed that the description claimed too much. A second tab with the original address also closes the
    window within 30 s. The description was corrected, not the code.
  - The permission check of the tool stopped the reviewer's first merge command: its text already reported a check that had not
    run yet. The reviewer ran it, and then wrote the verdict from the result.
  - Deliberate faults by the author: 7, all caught.
- **Effort:** about 15 min of wall-clock time; 1 human prompt; 28 API calls since batch 86; output 39 k / cache write 0.49 M /
  cache read 6.7 M
- **Not verified:** LW-352 with a broken TeX installation on Windows; LW-348 with the real page in a browser (the reviewer used
  Firefox with a small test page)

### Batch 86: 2027-01-01 (17:52 to 18:23), two findings of the reviews of batch 84
- **PRs:** #414 and #415 (2 code; +187 / -40); #412 and #413 were merged by the user's decision before it
- **Cards closed:** LW-350, LW-351, LW-106; new: LW-352 (from the review)
- **Decisions:** the user set the start time (after 14:50 local time) to stay within a usage limit
- **Challenges and reviews:** both approved at the first review.
  - LW-351: 56 small documents compiled before the change showed that the commands do not treat a percent sign alike: for two
    it starts a comment, for the others it is the delimiter. The rule came from that table.
  - Tests and deliberate faults found two more places where a command was hidden.
  - A first version was linear but slow for options that never close. The full test run went over its time limit, and a new worst
    case in the tests now covers it.
  - The reviewer compiled 530 random documents where the old and the new code differ: 71 hid a command before, none does now.
  - Deliberate faults by the author: 16 for LW-351, one not caught, in a text that stops TeX with an error.
- **Effort:** about 31 min of wall-clock time; 1 human prompt; 41 API calls since batch 85; output 54 k / cache write 0.37 M /
  cache read 11.2 M
- **Not verified:** LW-350 with a broken TeX installation on Windows; macOS for both PRs when this was written (no machine in the
  PR runs)

### Batches 83 to 85: 2027-01-01 (15:31 to 16:51), the About window, LaTeX that hides commands, and suggestions while typing
- **PRs:** #407 to #412 (5 code, 1 build; +1237 / -82); #412 was still open when this was written
- **Cards closed:** LW-324, LW-322 (batch 83); LW-165, LW-349 (batch 84); LW-343 (batch 85); LW-106 waits for #412; new: LW-349,
  LW-350, LW-351 (the last two from the review)
- **Decisions:** none for the user, apart from the merge of #412, which changes a governance file
- **Challenges and reviews:** #408 and #411 needed a second round.
  - #411: the reviewer found that a window could freeze for good when a chapter is deleted while its file is read. All 1091 tests
    had passed. After the fix, 20,000 random interleavings of typing, saving and events lost no text.
  - LW-349: two rules for the percent sign looked right and failed against the real TeX engines. The third one hid no command in
    635 documents per engine. The reviewer then looked only at documents where the old and the new code differ: 98 of 600 hid a
    command before, 6 do now (LW-351).
  - LW-106: a line in `go.mod` replaced the package list that the card proposed, which would have left out one of our packages.
  - LW-165 was written on Linux. Its tests ran for the first time on the Windows machine of the CI, and passed.
  - A time limit stopped a script that puts faults into the code, and one fault stayed in the file. A check found it before the
    commit.
  - Deliberate faults by the author: 57. Six were not caught at first: they led to new tests, or to code that was not needed and
    was removed.
- **Effort:** about 80 min of wall-clock time; 3 human prompts; 127 API calls since batch 82; output 207 k / cache write 1.91 M /
  cache read 29.3 M
- **Not verified:** a real TeX engine under the memory limit on Windows; LW-343 in the real app, because no plugin can run yet

### Batches 81 and 82: 2027-01-01 (13:55 to 14:43), the address of a detached window, and small old cards
- **PRs:** #401 to #405 (4 code, 1 tests only; +615 / -88); #401 was still open when this was written
- **Cards closed:** LW-347 (batch 81); LW-287, LW-235, LW-232 (batch 82); LW-332 waits for #401; new: LW-348 (from the review)
- **Decisions:** asked of the user in #401: a detached window whose page never connects closes after 2 minutes, a new case of
  `companion:closed` (D-51)
- **Challenges and reviews:** 4 of 5 approved at the first review.
  - #401 was escalated. The author had read the contract as unchanged, because the form of the calls is the same. The reviewer
    showed that one line says when an event is sent, and that this had changed.
  - LW-287 asked what happens to a quit while the folder dialog is open. A run of the real app answered it in a minute: the quit
    waits for the dialog. The fix removed more code than it added to the app.
  - LW-232 was already solved by a later card. Only the check between the two languages was missing.
  - For LW-347 the reviewer compared the old and the new code on 60,000 random documents: 3,700 wrong answers are now right or
    dropped, 143 right ones are now dropped, and 9 right ones are now wrong.
  - Rules that exist in Go and in TypeScript are now tested with one shared file in two more places (image paths, session).
  - Deliberate faults by the author: 38. Two in #401 were not caught at first, one of them found by the reviewer.
- **Effort:** about 48 min of wall-clock time; 2 human prompts; 79 API calls since batch 80; output 109 k / cache write 1.02 M /
  cache read 18.7 M
- **Not verified:** the menu item "Move to new window" in the real app for #401 (the test called its function; Firefox was real);
  #402 and #404 in the real app; #403 on Windows and macOS by hand; macOS on main for #402 to #405 when this was written

### Batches 78 to 80: 2027-01-01 (13:08 to 13:52), comments, text from another window, and quitting
- **PRs:** #393 to #399 (6 code, 1 tests only; +1006 / -72)
- **Cards closed:** LW-345, LW-346 (batch 78); LW-335, LW-336, LW-342 (batch 79); LW-328, LW-338 (batch 80); new: LW-347 (from the
  review)
- **Decisions:** none by the user beyond "go on with the next batch", twice; the agent chose the cards
- **Challenges and reviews:** 6 of 7 approved at the first review.
  - #393 was sent back: a comment begun while another one was being written stored the first one twice. That was new in the PR. The
    author's test looked at the list on the screen, which hid the second copy; the new one looks at the saved file.
  - LW-335 was half solved by an earlier card. The other half had a cause that the card did not name: the panel took the cursor that
    the app puts back for a move of the author. A test through the whole editor showed it, and one of the panel alone did not.
  - LW-346 led to a second error that nobody had reported: a reference lost its target in the PDF when a comment or a footnote stood at
    the start of the target.
  - Deliberate faults by the author: 66 in six PRs, none in #396, where the reviewer then tried two. Some survived at first and led to
    better tests or to less code. One in #397 is still not caught, because only a race would show it.
  - The longest frontend test ran out of its 5 s once, with the Go tests running at the same time. It now has 20 s.
  - The reviewer found that a property typed for an empty paragraph can still go to its neighbour in a rare case (LW-347), and that a
    limit named in the text of #398 does not exist.
- **Effort:** about 44 min of wall-clock time; 2 human prompts; 99 API calls since batch 77; output 146 k / cache write 0.85 M /
  cache read 26.8 M
- **Not verified:** a real PDF of a chapter with comments; a real detached window and a real browser for #393 and #398; the wait for a
  layout save in the real app (#397); Windows and macOS by hand; macOS on main for #398 and #399 when this was written

### Batch 77: 2027-01-01 (12:51 to 13:07), comments of the author
- **PRs:** #391 (1 code; +859 / -45)
- **Cards closed:** LW-344; new: LW-345, LW-346 (from the review)
- **Decisions:** the user approved the card, proposed by the agent: after batch 76 the annotations panel had nothing to show. The
  agent made the other choices, listed in the PR
- **Challenges and reviews:** #391 was approved at the first review.
  - Reading the Go validation before writing the card showed that deleting text with a comment would have made every later save of
    the chapter fail. That became a condition of the card.
  - It also fixes three findings of the review of #390, one of them a regression: Undo went one letter at a time in a second pane.
  - 45 mutations by the author: five survived at first and led to better tests; one of them showed a real case. The reviewer tried
    13, and all were caught.
  - The reviewer found two ways to lose a changed comment that is not saved yet (LW-345), and that a comment between two hyphens
    changes the exported book (LW-346).
- **Effort:** about 16 min of wall-clock time; 1 human prompt; 39 API calls since batch 76; output 73 k / cache write 0.24 M /
  cache read 8.1 M
- **Not verified:** a PDF of a chapter with comments; the dark theme by eye; a real detached window; Windows and macOS by hand;
  macOS on main for #391 when this was written (it passed on the PR)

### Batch 76: 2026-12-29 (17:34 to 17:44) and 2027-01-01 (12:50 to 12:57), the annotations panel
- **PRs:** #390 (1 code; +899 / -10)
- **Cards closed:** LW-096; new: LW-343
- **Decisions:** the user approved the card, which the agent had proposed as a new usable function. That was wrong: nothing in the
  app made annotations yet, so the panel was empty for the user. The agent said so only after the work was done
- **Challenges and reviews:** #390 was approved at the first review.
  - Only the real app showed that Accept right after typing was refused: the last keys arrive while the first save runs.
  - 29 mutations by the author: two survived at first. The reviewer tried 16 and three survived; batch 77 added the tests.
  - The reviewer found a regression with two panes, fixed in batch 77.
- **Effort:** about 17 min of wall-clock time in two parts, with a pause of three days between them; 2 human prompts; 34 API calls
  since batch 75; output 59 k / cache write 0.67 M / cache read 6.7 M. Batch 77 began during the review: the agent's calls after
  12:51 count there, and the reviewer's calls until the merge count here
- **Not verified:** a real plugin; the light theme by eye (seen in batch 77); Windows and macOS by hand

### Batch 75: 2026-12-29 (17:18 to 17:32), a save cut off when quitting on Windows
- **PRs:** #388 (1 code; +26 / -20)
- **Cards closed:** LW-341 (priority); new: LW-342 (from the review)
- **Decisions:** the user approved the batch; the agent chose the new limit (6 s) and asked for two green Windows runs before the
  merge, since the failure was occasional
- **Challenges and reviews:** #388 was approved at the first review.
  - Two limits of 2 s, set in different packages, cancelled each other out. One is now written in terms of the other.
  - The old test failed only now and then, on Windows. The new one fails every time with the old limit, also on Linux.
  - The failed job passed when it was run again on the same commit without the fix, so a green rerun alone proves little here.
  - The reviewer found that a layout save in progress is not waited for either (LW-342; no text is lost).
  - 3 mutations by the author, all caught.
- **Effort:** about 14 min of wall-clock time, most of it waiting for two Windows runs; 1 human prompt; 35 API calls since batch 74;
  output 27 k / cache write 0.44 M / cache read 8.5 M
- **Not verified:** a real Windows machine with a program that holds the file; Windows ending the session; two saves in a row that
  both use all of their retries; macOS on main for #384, #386 and #388 when this was written

### Batch 74: 2026-12-29 (17:07 to 17:17), small flaws in footnotes and links
- **PRs:** #386 (1 code; +203 / -29)
- **Cards closed:** LW-337, LW-339, LW-340; new: LW-341 (priority)
- **Decisions:** the user approved the batch, proposed by the agent: flaws in features the user was about to try
- **Challenges and reviews:** #386 was approved at the first review, with two nits left as they are.
  - The Windows job on main failed after #384, in a Go test that neither #384 nor #386 touches: quitting waits 2 s for a save,
    and a save may retry for 2 s while Windows holds the file. The last text can be lost, so LW-341 has priority. The agent asked
    the reviewer to hold #386, but it was already merged, with its own Windows job green.
  - 19 mutations by the author: five survived at first; better tests catch four, and the fifth has no effect in the app. The
    reviewer tried 9 and one survived.
- **Effort:** about 10 min of wall-clock time; 1 human prompt; 31 API calls since batch 73; output 43 k / cache write 0.45 M /
  cache read 7.2 M
- **Not verified:** a physical mouse in the app itself; Windows and macOS by hand; macOS on main for #384 and #386 when this was
  written; what held the file in the failed Windows job

### Batch 73: 2026-12-29 (16:52 to 17:05), footnotes
- **PRs:** #384 (1 code; +809 / -13)
- **Cards closed:** LW-093; new: LW-339, LW-340 (from the review)
- **Decisions:** the agent chose the card (a writer could not make a footnote); its other choices are listed in the PR
- **Challenges and reviews:** #384 was approved at the first review.
  - The text of a note is edited in a second editor whose document is the footnote itself, so the schema and the history of the
    chapter also hold for it.
  - The reviewer found four minor flaws in the real app: the focus lost after an Undo, a cursor left inside a hidden note, a lost
    click, and a popover that does not follow the Inspector.
  - 25 mutations by the author are caught; three survived at first and led to better tests. The reviewer tried 9 and one survived
    (LW-340).
- **Effort:** about 13 min of wall-clock time; 1 human prompt; 28 API calls since batch 72; output 63 k / cache write 0.55 M /
  cache read 7.1 M
- **Not verified:** the dark theme by eye; a printed PDF with notes; input methods; a physical mouse in the app itself; Windows and
  macOS by hand; macOS on main for #384 when this was written (it passed for #382)

### Batch 72: 2026-12-29 (15:11 to 15:42), links and cross-references
- **PRs:** #382 (1 code; +1421 / -79)
- **Cards closed:** LW-095; new: LW-337, LW-338 (from the review)
- **Decisions:** none by the user; the agent's choices are listed in the PR
- **Challenges and reviews:** #382 was approved at the first review.
  - Ctrl+Click on a reference never reached the app: the installed ProseMirror calls that handler only where a drag may start.
    The older tests passed because they called the handler directly. A real click in a browser showed it.
  - Opening a chapter at an exact place did not put the cursor there. The real app showed it, not the tests.
  - The author's guard against a drag that ends on a reference blocks Ctrl+Click inside a selection. The reviewer found it.
  - 33 mutations by the author are caught; four survived at first: two led to better tests, two showed code that was not needed.
    The reviewer tried 10 and five survived (LW-338).
- **Effort:** about 32 min of wall-clock time, with the wait for CI; 1 human prompt; 51 API calls since batch 71; output 87 k /
  cache write 0.67 M / cache read 9.9 M
- **Not verified:** a physical mouse in the app itself; a real companion window; Windows and macOS by hand; macOS on main for #382
  when this was written (it passed for #380)

### Batch 71: 2026-12-29 (14:58 to 15:10), the flaws the user found by hand
- **PRs:** #380 (1 code; +473 / -34)
- **Cards closed:** LW-334; new: LW-336 (from the review)
- **Decisions:** the user confirmed the agent's proposal: a gear for the settings, a new project opens its first chapter, one
  click opens a chapter
- **Challenges and reviews:** #380 was approved at the first review.
  - The first version passed all its tests, but in a browser with a real keyboard the cursor was not in the text of a new
    project: the focus was asked for before the editor was in the page. The tests had loaded the text in another order. One test
    now covers that order.
  - 22 mutations by the author and 6 by the reviewer, all caught.
- **Effort:** about 12 min of wall-clock time; 1 human prompt; 39 API calls since batch 70; output 56 k / cache write 0.70 M /
  cache read 9.0 M
- **Not verified:** a real mouse in the app itself; Windows and macOS by hand; macOS on main for #380 when this was written (it
  passed for #378)

### Batch 70: 2026-12-29 (13:48 to 14:16), the Inspector, and the user's first test by hand
- **PRs:** #378 (1 code; +1482 / -13)
- **Cards closed:** LW-094; new: LW-334 (from the user's test), LW-335 (from the review)
- **Decisions:** the usability fixes of LW-334 come later, after this batch (user)
- **Challenges and reviews:** #378 was refused once, then approved.
  - Text typed in a field of the panel was lost when the author clicked a toolbar button without leaving the field first. The
    author had told the reviewer that text not yet left was untested; the reviewer found the loss in the real app.
  - Before this batch the user made a new project and could not type. The agent reproduced a real obstacle (no chapter was open)
    and reported it as the cause. The user then gave another one: in the dark theme, the space beside the text looks like the
    text area, and a click there does nothing. 69 batches of automated tests had shown neither problem.
  - 41 mutations by the author; six survived at first: five led to better tests, and one showed a check that was not needed. The
    reviewer tried 18, all caught.
- **Effort:** about 30 min of wall-clock time for the card; 3 human prompts, and 5 commands the user ran in the terminal; 78 API
  calls since batch 69, with the help for the user's test; output 118 k / cache write 0.66 M / cache read 21.0 M
- **Not verified:** a real mouse in the app itself, and the panel on Windows and macOS; a real plugin; a project switch with text
  still in a field; macOS on main for #378 when this was written (it passed for #375)

### Batch 69: 2026-12-29 (03:47 to 04:12), panes that follow each other and safer saves of the layout
- **PRs:** #375, #376 (1 code, 1 contract; +690 / -55)
- **Cards closed:** LW-097, LW-331; new: none
- **Decisions:** D-52, a save of the layout names its project, and an unusable session file is kept (user, by merging #376). Panes
  with the same chapter follow by position, beyond the card (user).
- **Challenges and reviews:** #375 was refused once, then approved; #376 went to the user with a recommendation to accept.
  - The first version of #375 did nothing in any chapter written in the app: it needed anchors, and the app never creates them.
    The author's tests passed because their texts had anchors written in by hand. The author had also told the user, without
    checking, that each paragraph has an id. The reviewer found both by running the real app.
  - 35 mutations by the author; five survived at first: three led to better tests, and two showed checks that were not needed.
    The reviewer tried 19, all caught.
- **Effort:** about 25 min of wall-clock time, including one question to the user; 3 human prompts (one of them for the telemetry
  of batch 68); 71 API calls since batch 68; output 93 k / cache write 0.71 M / cache read 17.7 M
- **Not verified:** a real mouse and keyboard, and both changes in the app on Windows and macOS; panes with different chapters,
  which need LW-094; macOS on main for #375 when this was written (it passed for #376 and batch 68)

### Batch 68: 2026-12-29 (03:27 to 03:41), cursor kept by the pane shortcuts and two cases of closing a detached window
- **PRs:** #372, #373 (2 code; +366 / -41)
- **Cards closed:** LW-330, LW-333; new: none
- **Decisions:** none new
- **Challenges and reviews:** both approved first time, with three small notes that need no card.
  - Both cards came from earlier reviews (#369 and #370), not from new features.
  - 19 mutations by the author; one survived at first, because another timer hid the missing time limit, and led to a stricter
    test. The reviewer tried 16, and 4 survived.
  - The reviewer ran #372 in the real app without a screen, with keys sent by a script: the cursor stayed in place.
- **Effort:** about 14 min of wall-clock time; 2 human prompts (one of them for the telemetry of batch 67); 42 API calls since
  batch 67; output 47 k / cache write 0.50 M / cache read 10.2 M
- **Not verified:** a real keyboard; #373 with a real browser; macOS on main when this was written (it passed for batch 67)

### Batch 67: 2026-12-29 (02:18 to 03:21), Wails upgrade, saved layout and detached tabs
- **PRs:** #368, #369, #370 (1 code, 1 contract, 1 dependency upgrade; +3011 / -484)
- **Cards closed:** LW-329, LW-089, LW-104; new: LW-330, LW-331, LW-332, LW-333
- **Decisions:** D-51, a detached window closes in agreement with its page, and a new event tells the main window (user, by
  merging #370). Wails went from v2.11.0 to v2.17.6 in its own PR (user).
- **Challenges and reviews:** #369 approved first time; #368 went to the user with a recommendation to accept; #370 was refused
  once, then went to the user.
  - In #370 the reviewer found that a detached page could not save its layout after a reload and a second split: ids were
    repeated, and Go refuses that. Neither the author's tests nor the run in the real app had this sequence.
  - The author reported the tests of #370 as passing from the count alone (832 of 832), but the run ended with an error. CI
    found it. The author now reads the exit code too.
  - The new Wails sends errors in another form, which would have turned every message into "[object Object]". The author found
    this before the merge.
  - 43 mutations by the author; four survived at first, and led to three better tests and the removal of a needless check. The
    reviewer tried 42 on #369 and #370, and 13 survived; one of them got a test in #370.
- **Effort:** about 63 min of wall-clock time, including about 15 min waiting for the approval of #370; 4 human prompts; 126
  API calls since batch 66; output 207 k / cache write 1.57 M / cache read 32.3 M
- **Not verified:** detached tabs with a real keyboard and mouse, on Windows and macOS, and in browsers other than Firefox; the
  real app after the last fixes of #370; macOS on main for #370 when this was written (it passed for #368 and #369)

### Batch 66: 2026-12-28 (19:07 to 19:45), automatic vulnerability check and companion windows in the app
- **PRs:** #365, #366 (1 code, 1 contract; +1102 / -231)
- **Cards closed:** LW-326, LW-327 (split from LW-081); new: LW-328
- **Decisions:** one accepted exception in the scan, GO-2026-6862 in Wails v2.11.0, which the app's settings do not trigger.
- **Challenges and reviews:** the code PR was approved first time; the contract PR went to the user after one fix.
  - The first scan found 30 known vulnerabilities in the standard library of Go 1.26.0, in code the app uses. The app is now
    built with Go 1.26.12.
  - The author's scan missed the window code twice: on every system without the build tags of the app (found by the author), and
    on Windows, where govulncheck cannot follow the callbacks (found by the reviewer).
  - After the approval, Windows CI failed on a new test that removed its folder before the project was closed. The app was right.
  - 14 mutations by the author, all caught; the reviewer named three more faults that no test covers (LW-328).
- **Effort:** about 38 min of wall-clock time, then a wait for the user's approval of #365 (merged 02:17 on 2026-12-29); 3 human
  prompts; 61 API calls; output 73 k / cache write 0.73 M / cache read 16.3 M
- **Not verified:** macOS on main for #365 when this was written (it passed for #366 and for all of batch 65); companion windows
  have no button yet (LW-104)

### Batch 65: 2026-12-28 (18:25 to 19:01), trust for imported fonts and the companion window server
- **PRs:** #361, #362, #363 (2 code, 1 ADR; +1434 / -28)
- **Cards closed:** LW-181, LW-076; new: LW-325
- **Decisions:** ADR-0001 pins `coder/websocket` at v1.8.17 instead of v1.8.15 (user).
- **Challenges and reviews:** both code PRs approved first time; the ADR went to the user with a recommendation to accept.
  - The version pinned on 2026-12-06 got a high-severity advisory on 2026-12-17 (memory exhaustion in the handshake). The author
    found it while reading the release notes, before any merged code used the library. No automatic check would have reported it.
  - 34 mutations by the author, 33 caught; the other changes nothing that can be observed. The reviewer named three more
    checks of the server that no test covers.
  - In a headless Firefox, the reviewer saw that a sandboxed plugin panel could not load its own files (LW-325).
- **Effort:** about 36 min of wall-clock time, with a pause at the usage limit; 3 human prompts; 53 API calls; output 93 k /
  cache write 1.20 M / cache read 10.7 M
- **Not verified:** macOS on main for #361 and #363 when this was written; the server is not connected to the app yet (LW-081)

### Batch 64: 2026-12-28 (18:16 to 18:30), notices that stand only in source file headers
- **PRs:** #360 (1 code; +1048 / -208)
- **Cards closed:** LW-323
- **Decisions:** none new
- **Challenges and reviews:** approved first time with three small notes; 16 mutations by the author, all caught after better tests for two.
- **Effort:** about 14 min of wall-clock time; 1 human prompt; 21 API calls until batch 65 started; output 37 k / cache write 0.41 M /
  cache read 4.4 M
- **Not verified:** nothing known; macOS passed on main after the merge

### Batch 63: 2026-12-28 (17:54 to 18:06), third-party notices and the claim on the font cache
- **PRs:** #357, #358 (2 code; +3692 / -3, of which 3029 lines are the generated notices)
- **Cards closed:** LW-126, LW-318; new: LW-323, LW-324
- **Decisions:** none new
- **Challenges and reviews:** both approved first time; 15 mutations by the author, all caught after one test was corrected.
  - The app ships 19 Go modules, the Go standard library, 108 npm packages and one font. All have
    permissive licenses.
  - The reviewer found two notices that stand only in source file headers, both in the Windows binary (LW-323).
- **Effort:** about 12 min of wall-clock time, the first batch that did not wait for macOS; 1 human prompt; 23 API calls;
  output 44 k / cache write 0.32 M / cache read 6.6 M
- **Not verified:** macOS on main for #358 when this was written. It passed for #357 and for all of batch 62.

### Batch 62: 2026-12-28 (16:47 to 17:45), signed plugin licenses, and macOS no longer blocks a merge
- **PRs:** #354, #355 (2 code; +591 / -52)
- **Cards closed:** LW-321, LW-117; new: LW-322
- **Decisions:** a PR merges once Linux and Windows are green. macOS is checked on main after the merge, and a real failure there
  becomes a priority card (user).
  - The author and the reviewer had been waiting for macOS before every merge, which no rule asked for. The user questioned it.
  - The two faults found so far that exist only on macOS (LW-290, LW-292) were small, local fixes.
- **Challenges and reviews:** both approved first time; 17 mutations by the author, all caught.
  - LW-117 asked for a behaviour that LW-114 had already added, so its PR has only tests. In 205 documents per engine, TeX ran no
    command that the lexer hides. With the rule removed, the same test reports 494.
- **Effort:** about 58 min of wall-clock time; 5 human prompts; 68 API calls; output 67 k / cache write 0.98 M / cache read 14.8 M. This
  includes the merges of batches 57, 60 and 61.
- **Not verified:** known vulnerabilities of the raised `golang.org/x` versions; macOS for #352 and #354 when this was written

### Batch 61: 2026-12-28 (16:04 to 17:43), more hidden TeX commands and offline plugin licenses
- **PRs:** #352, #353 (2 code; +675 / -19)
- **Cards closed:** LW-319, LW-065; new: LW-321
- **Decisions:** a license never outlives the date that the server gives, which the contract did not define.
- **Challenges and reviews:** both approved first time; 25 mutations, all caught after two more cases and one needless condition removed.
  - 60,000 generated inputs give the same errors as before the change. The new hook warning appears 9 times in 909 packages of TeX Live.
  - The author wrote that the license format was still open. The reviewer pointed to ADR-0001, which had chosen it (LW-321).
- **Effort:** about 44 min until the next batch started, then waiting for macOS (six attempts of #352, which got no machine; two of
  #353); 1 human prompt; 40 API calls; output 67 k / cache write 0.87 M / cache read 9.0 M

### Batch 60: 2026-12-28 (15:41 to 17:03), the search index and grouped export warnings
- **PRs:** #350, #351 (2 code; +969 / -15)
- **Cards closed:** LW-072, LW-320; new: none
- **Decisions:** none new
- **Challenges and reviews:** both approved first time with minor findings; four were fixed and approved again. 29 mutations, all caught.
  - 100 chapters of 10,000 words are indexed in about 0.9 s. A save of such a chapter costs about 9 ms more.
  - 329 warnings of one local package now show as one entry.
- **Effort:** about 22 min until the next batch started, then waiting for macOS (two attempts of #350, five of #351); 1 human prompt;
  39 API calls; output 66 k / cache write 0.18 M / cache read 10.3 M
- **Not verified:** the grouped warnings in the running app; the index is not connected to the app yet

### Batch 59: 2026-12-28 (15:24 to 15:49), warnings for indirect TeX commands and plugin permissions
- **PRs:** #348, #349 (2 code; +951 / -11)
- **Cards closed:** LW-118, LW-066; new: LW-318, LW-319, LW-320
- **Decisions:** none new
- **Challenges and reviews:** both approved first time; 26 mutations, 25 caught and one that changes nothing.
  - The reviewer compared 60,000 inputs with main: the 144,210 errors are identical, so the change only adds warnings.
  - The reviewer also found forms with no warning, three of them proven with TeX (LW-319).
- **Effort:** about 18 min until the next batch started; 1 human prompt; 25 API calls; output 67 k / cache write 0.73 M / cache read 4.6 M

### Batch 58: 2026-12-28 (15:06 to 16:21), `^^` notation as TeX reads it and vulnerable test packages
- **PRs:** #346, #347 (2 code; +119 / -80)
- **Cards closed:** LW-119, LW-127; new: none
- **Decisions:** none new
- **Challenges and reviews:** both approved first time; 11 mutations, all caught.
  - 4,000 random inputs per engine showed no hidden command. In the review, 207 of 330 forms ran in TeX, and all were reported.
  - `npm audit` went from five findings to none.
- **Effort:** about 17 min until the next batch started, then waiting for macOS (five attempts of #346); 1 human prompt; 47 API calls;
  output 59 k / cache write 0.15 M / cache read 14.6 M

### Batch 57: 2026-12-28 (14:54 to 17:19), the font cache during long exports and one namespace rule
- **PRs:** #344, #345 (2 code; +486 / -157)
- **Cards closed:** LW-184, LW-135; new: none
- **Decisions:** option names keep `_`, unlike the card's comment asked, because saved projects already have such names.
- **Challenges and reviews:** both approved first time; 27 mutations, all caught. Five tests of the font cache pass with a real TeX.
- **Effort:** about 13 min until the next batch started, then waiting for macOS (nine attempts of #344); 1 human prompt; 27 API calls;
  output 47 k / cache write 0.26 M / cache read 5.9 M

### Batch 56: 2026-12-28 (14:41 to 15:19), includepdfmerge braces and a timing test that failed under load
- **PRs:** #342, #343 (2 code; +133 / -101)
- **Cards closed:** LW-316, LW-317; new: none
- **Decisions:** none new
- **Challenges and reviews:** both approved first time; 13 mutations of #342, all caught.
  - The list reader agrees with the real pdfpages on 3,522 lists.
  - The timing test failed in 9 of 28 runs under load before the change and in none after. Under a heavier load the reviewer saw 1
    failure in 98, against 21 in 70 on main.
- **Effort:** about 13 min until the next batch started (two attempts of #342 on macOS); 1 human prompt; 15 API calls; output 30 k /
  cache write 0.28 M / cache read 4.2 M

### Batch 55: 2026-12-28 (11:59 to 13:06), package names in `^^` notation and a stricter fuzz test
- **PRs:** #338, #339, #340 (2 code, 1 contract; +160 / -26)
- **Cards closed:** LW-156, LW-223; new: LW-317
- **Decisions:** D-18 notes that lualatex may hyphenate the words that touch a run of hyphens, and that this is accepted (merged with the
  user's approval).
- **Challenges and reviews:** both code PRs approved first time; 9 mutations: 8 caught at first and the other after one more case.
  - The expected names came from 23 forms of the argument run in the three engines. The reviewer compared 750 random ones: one differed,
    in a form that affects no package name.
  - One local test run failed under load and the author did not keep its output. The reviewer reproduced a failure of the same kind, on
    main too: a test that compares two short timings (LW-317).
- **Effort:** about 67 min of wall-clock time, most of it waiting for macOS (four attempts of #338, one of #339); 82 API calls; output
  64 k / cache write 1.0 M / cache read 17.2 M. This includes the merges of batches 47 to 54.

### Batch 54: 2026-12-28 (11:44 to 13:12), includepdfmerge lists and the slug of an export profile
- **PRs:** #336, #337 (2 code; +310 / -54)
- **Cards closed:** LW-180, LW-224; new: LW-316
- **Decisions:** the slug rule is checked when the profiles are saved, not when a project is opened as the card suggested, so that an old
  project with another slug still opens.
- **Challenges and reviews:** both approved first time; 19 mutations, all caught after three more cases.
  - The list reader was compared with the code of pdfpages on 1,412 lists. That covered the names it stores, not the files it opens, and
    the reviewer found a difference there: for doubled braces the check can report a missing file (LW-316).
  - Three old expectations changed, because the card asks for the opposite of what they said.
- **Effort:** about 15 min until the next batch started, then waiting for macOS (two attempts of #336, five of #337); 33 API calls;
  output 54 k / cache write 0.65 M / cache read 7.4 M
- **Not verified:** the slug refusal was seen only in tests, not in the running app

### Batch 53: 2026-12-28 (11:20 to 12:06), one copy of a saved document and the font cache of macOS
- **PRs:** #334, #335 (2 code; +198 / -40)
- **Cards closed:** LW-234, LW-294; new: none
- **Decisions:** the four renames of the font cache go through one method, so that a test on Linux can refuse them as macOS 15 does.
- **Challenges and reviews:** both approved first time, with no findings; 10 mutations, all caught. The new cache tests passed 60 times
  in a row.
- **Effort:** about 24 min until the next batch started, then waiting for macOS (two attempts of #334, three of #335); 21 API calls;
  output 24 k / cache write 0.73 M / cache read 5.2 M

### Batch 52: 2026-12-28 (10:56 to 12:04), settings on quit and the EPUB pipeline tests
- **PRs:** #331, #332, #333 (2 code, 1 contract; +259 / -32)
- **Cards closed:** LW-289, LW-239; new: none
- **Decisions:** the contract text of LW-289 went in its own PR, merged with the user's approval after the code.
- **Challenges and reviews:** both code PRs approved first time; 19 mutations, 15 caught.
  - Three of the other four are in a size limit that is checked twice on purpose: only removing both checks fails a test, and it does.
  - The fourth showed a check in #331 that was not needed. It was removed.
- **Effort:** about 24 min until the next batch started, then waiting for macOS (four attempts of #331, three of #332); 36 API calls;
  output 46 k / cache write 0.25 M / cache read 8.0 M
- **Not verified:** a settings save that takes longer than 3 s on quit is still asked about

### Batch 51: 2026-12-28 (10:46 to 11:37), end of a late reload and the import package
- **PRs:** #329, #330 (2 code; +474 / -103)
- **Cards closed:** LW-228, LW-315; new: none
- **Decisions:** a path with `..` stays refused even inside the project, because TeX refuses it too. Only the message was wrong.
- **Challenges and reviews:** both approved first time, with one nit each; 26 mutations: 21 caught at first, 3 more after adding cases, and
  2 that only change the speed.
  - 80 files that all import each other took 32 s to collect in the review of batch 50, and now take 0.4 s.
- **Effort:** about 9 min until the next batch started, then waiting for macOS (three attempts of #329); 18 API calls; output 40 k /
  cache write 0.28 M / cache read 4.8 M

### Batch 50: 2026-12-28 (10:13 to 10:54), engine conditionals and files read with import
- **PRs:** #327, #328 (2 code; +704 / -68)
- **Cards closed:** LW-314, LW-295; new: LW-315
- **Decisions:** a branch is left out of the engine check only when nothing in the file makes its meaning or its end uncertain.
- **Challenges and reviews:** 1 of 2 approved first time; 39 mutations, all caught after adding the missing cases.
  - #327 was rejected once: it dropped branches that TeX runs, for example after `\let\iftutex\iftrue`. The reviewer found this by
    comparing it with the real engines on random sources. After the fix, the reviewer's 498 runs lost no branch.
  - #328 was approved with 3 minor findings, parked as LW-315.
- **Effort:** about 34 min until the next batch started; the final head of #327 was green on the first attempt, #328 needed two;
  53 API calls; output 109 k / cache write 0.87 M / cache read 10.6 M
- **Not verified:** each file is read on its own, so a conditional redefined in another file of the preamble is not seen

### Batch 49: 2026-12-28 (09:52 to 10:22), engine capabilities and reopening a project
- **PRs:** #325, #326 (2 code; +253 / -24)
- **Cards closed:** LW-155, LW-288; new: LW-314
- **Decisions:** the font and Lua checks ask what the engine can do, not its name. Reopening a project holds the window for 5 s at most.
- **Challenges and reviews:** both approved first time; 14 mutations: 13 caught, and the other showed a redundant condition, now removed.
  - The reviewer saw that the check reads branches the engine skips, which could refuse a preamble that compiles (LW-314, batch 50).
- **Effort:** about 20 min until the next batch started (two attempts of #326 on macOS); 46 API calls; output 46 k / cache write 0.43 M /
  cache read 13.7 M

### Batch 48: 2026-12-28 (09:41 to 10:07), plugin packages with a false directory and file access in the project
- **PRs:** #323, #324 (2 code; +452 / -81)
- **Cards closed:** LW-160, LW-142; new: none
- **Decisions:** node files are read and written through the open project folder, so an absolute symlink is refused even inside it.
- **Challenges and reviews:** 1 of 2 approved first time.
  - #323 was rejected once, for two major findings. A crafted zip64 record bypassed the new limit: 451 MiB allocated for a 57 MiB file, as
    before the change. And packages streamed by `zip -r -`, which main accepted, were refused.
  - On #324 the reviewer swapped a folder for a link to the outside during 4,000 operations: nothing outside was read or changed.
  - The mutations of #323 were all caught, and 9 of 10 on #324. The other leaks a file descriptor, which no test measures.
- **Effort:** about 11 min until the next batch started (two attempts of #324 on macOS); 32 API calls; output 53 k / cache write 0.46 M /
  cache read 6.3 M

### Batch 47: 2026-12-28 (09:20 to 13:00), size of plugin.json and an emitter that panics
- **PRs:** #321, #322 (2 code; +162 / -9)
- **Cards closed:** LW-313, LW-131; new: none
- **Decisions:** the log of a panic in an emitter leaves out the content of the event, which can hold the author's text.
- **Challenges and reviews:** both approved first time; one minor finding on #321 was fixed before the merge; 9 mutations, all caught.
  - #322 waited 3 h 37 min for a macOS machine: its CI needed 13 attempts, while the next eight batches were started.
- **Effort:** about 21 min until the next batch started; 38 API calls; output 32 k / cache write 0.26 M / cache read 9.5 M
- **Not verified:** nothing reads the new queue depth of an emitter yet; the companion windows will (LW-076)

### Batch 46: 2026-12-28 (09:03 to 09:19), one reading of plugin.json and features of the generated TeX
- **PRs:** #318, #319 (2 code; +394 / -103)
- **Cards closed:** LW-138, LW-145; new: LW-313 (size limit for plugin.json)
- **Decisions:** the check of the manifest keys also covers a package before its signature is verified, not only `ParseManifest`.
- **Challenges and reviews:** 1 of 2 approved first time; 19 mutations on the final code, all caught.
  - #318 was rejected once: the new check copied the path of a value once per sibling when the path was deep, so a 629-byte package
    kept the reader busy for 10.2 s before the signature was checked. The author had already removed one such cost before the review.
  - The fix the reviewer suggested still had the cost when the siblings were lists or objects. The author used one shared stack
    instead; the same package now takes 68 ms.
  - #319: on 80,000 random documents the TeX was the same as before, and the path of an error was right in all 37,681 failing ones
    (it was wrong in 16,814 on the old code).
- **Effort:** about 16 min of wall-clock time; full CI green on the first attempt for both final heads; 36 API calls;
  output 57 k / cache write 0.62 M / cache read 6.8 M
- **Not verified:** no plugin can be installed from the app yet, so the manifest check was seen only in tests; a flat 20 MB manifest
  still takes about 3 s (LW-313)

### Batch 45: 2026-12-28 (03:14 to 04:34), order of the anchors and defaults that could not be saved
- **PRs:** #315, #316 (2 code; +71 / -9)
- **Cards closed:** LW-144, LW-312; new: none
- **Decisions:** no-break spaces stay in the text of an anchor, except at its ends, as the card asked. The number check is the one the
  save uses, not a copy.
- **Challenges and reviews:** both approved first time, with one nit each that changes nothing in the app; 7 mutations, all caught.
  - The reviewer compared old and new code on 60,000 random documents: the anchors were the same, and only the order changed, in
    documents with footnotes.
  - A side effect seen by the author: in an EPUB, a cross-reference that shows the title of its target keeps the no-break spaces.
- **Effort:** about 79 min of wall-clock time, about 76 of them after the PRs were open, mostly waiting for a macOS machine (four
  attempts of #315 and two of #316 got none); 29 API calls; output 24 k / cache write 0.71 M / cache read 7.3 M
- **Not verified:** the app's screens do not use the list of anchors yet, so its new order was seen only in tests

### Batch 44: 2026-12-28 (02:35 to 03:14), a test that depended on speed and the defaults of properties
- **PRs:** #312, #313 (2 code; +117 / -8)
- **Cards closed:** LW-136, LW-311; new: LW-312
- **Decisions:** the re-open test waits for an accepted save instead of a clock. Only the test changed.
- **Challenges and reviews:** both approved first time; 9 mutations on #313, all caught.
  - The guess of batch 43 about the Windows failure is confirmed: with 20 ms between the load and the save, the old test failed 5 of 5
    times with the same message. The reviewer could not reproduce it at first, having slowed down the write instead, and then did.
  - The first version of the new test was weaker: with the original defect put back, one run saw 1 lost save out of 91. Waiting 2 ms
    before the re-open raised that to 22 to 38 per run, about as many as the old test.
  - The reviewer found that a plugin can still declare a number that could not be saved (LW-312).
- **Effort:** about 39 min of wall-clock time, 28 of them waiting for a macOS machine (two attempts got none); 3 human prompts; 30 API
  calls; output 30 k / cache write 0.61 M / cache read 6.3 M
- **Not verified:** with only half of the original fix undone, the new test notices less often than the old one; another test, which does
  not depend on time, covers both halves

### Batch 43: 2026-12-28 (00:57 to 01:20), export presets of plugins and a false warning
- **PRs:** #309, #310 (2 code; +147 / -16)
- **Cards closed:** LW-139, LW-310; new: LW-311
- **Decisions:** the presets of a plugin follow the same path rule as the profiles of a project, taken out of `ValidateProfile` instead
  of copied. That touched more files than the card listed.
- **Challenges and reviews:** both approved first time with no findings; 9 mutations, all caught.
  - The reviewer compared old and new code on 20,000 random option catalogs and 400,000 random profiles: only the false warnings
    changed, and no accepted path left the project.
  - The first CI run of #309 failed on Windows in a test of another package: it saves while the project is opened again every 5 ms, and
    there no save was accepted, so it had nothing to check. Only that job was repeated, and it passed; LW-311 is to mend the test.
- **Effort:** about 23 min of wall-clock time, mostly waiting for CI; 1 human prompt; 40 API calls; output 28 k / cache write 0.42 M /
  cache read 7.5 M
- **Not verified:** the app cannot load plugins yet, so neither change can be seen in it; the cause of the Windows failure is a guess

### Batch 42: 2026-12-28 (00:47 to 00:56), limits of an option and solver warnings in the export
- **PRs:** #305, #306 (2 code; +264 / -41), #307 (contract; +2 / -1)
- **Cards closed:** LW-308, LW-309; new: LW-310
- **Decisions:** the user approved limits of 128 KiB per template and 500 choices per option, and a new code (PF-PRE-009) in the list of
  findings the export already shows. What the solver calls an error is a warning there: the export went on before too.
- **Challenges and reviews:** both approved first time; 9 mutations, all caught.
  - The template that ended the whole process (500,000 nested blocks) is refused by its length and is now a test.
  - The reviewer solved 708 preambles with the Core options, looking for warnings without a good reason, and found none. A project in a
    language with no match (Latin, Japanese) now gets a warning: until now it was set as Brazilian Portuguese without a word.
- **Effort:** about 9 min of wall-clock time; 1 human prompt; 29 API calls; output 35 k / cache write 0.25 M / cache read 6.9 M
- **Not verified:** the warnings were not looked at in the running app; the list shows any code, and the tests check the report behind it

### Batch 41: 2026-12-28 (00:15 to 00:46), plugin templates: signature first, and a work limit
- **PRs:** #301, #302 (2 code; +648 / -34), #303 (contract; +2 / -2)
- **Cards closed:** LW-306, LW-307; new: LW-308, LW-309
- **Decisions:** the user chose to switch off an option whose requirement has no value. The agent did not mark it as disabled by the engine, as
  first proposed, because changing the engine would then drop the author's value.
- **Challenges and reviews:** #302 approved first time; #301 took three rounds.
  - Round 1: the limit counted loop turns but not what a turn does. A 26 KB template ran for 40 s and was accepted; an 11 KB one took 2.7 GB.
  - Round 2: the fix measured each loop body again at every level, so 14 nested loops (253 bytes) took 13 s, before the limit could act.
  - Round 3: approved. The reviewer found that a very deep template ends the process inside Go's own parser (already in main; LW-309).
  - Random comparison by the reviewer: 60,000 templates and 40,000 catalogs. One template was newly refused, for its real work; no
    catalog that worked before changed.
- **Effort:** about 31 min of wall-clock time; 2 human prompts; 54 API calls; output 95 k / cache write 0.66 M / cache read 12.2 M
- **Not verified:** registering a select with very many choices is slow (3 s for 1,000 choices), left to LW-309

### Batch 40: 2026-12-28 (00:04 to 00:14), preamble templates checked early and a careful cleanup
- **PRs:** #298, #299 (2 code; +183 / -21)
- **Cards closed:** LW-147, LW-265; new: LW-306, LW-307
- **Decisions:** a default that means "no value" has its template parsed but not rendered; D-33 does not mention that case
- **Challenges and reviews:** both approved first time.
  - Checking templates early has a cost the author did not see: a plugin package now runs its templates before its signature is checked. The
    reviewer measured 0.94 s for a small manifest with an invalid signature. The app installs no plugins yet; LW-306 must come before it does.
  - The reviewer ran 400 failing project creations against a program writing in the same folder: in the 28 where its file got in, it was kept.
  - A mutation survived: the test of an empty path accepted any error. The test is now stricter.
- **Effort:** about 10 min of wall-clock time; 1 human prompt; 28 API calls; output 32 k / cache write 0.35 M / cache read 8.2 M
- **Not verified:** the failure of LW-307 (a required option with no default) was only read in the code

### Batch 39: 2026-12-27 23:44 to 2026-12-28 00:03, stricter preamble options and two flaky-test cards
- **PRs:** #295, #296 (2 code; +169 / -3)
- **Cards closed:** LW-130, LW-134, LW-137, LW-221, LW-233; new: none
- **Decisions:** three cards that change one function went into one PR, although they were written to run apart
- **Challenges and reviews:** #296 approved first time; #295 approved at the second round.
  - The first #295 refused a number default for a choice written as text, which the solver accepts on purpose. The author's own test stated the
    wrong rule, so tests and 13 caught mutations all agreed with the mistake; the reviewer found it by reading the function next to it.
  - LW-233 and half of LW-221 had been solved by earlier batches while the cards stayed open. They were closed by running their acceptance
    checks, with no change.
- **Effort:** about 20 min of wall-clock time, much of it waiting for macOS machines; no human prompt; 36 API calls; output 36 k /
  cache write 0.30 M / cache read 8.1 M
- **Not verified:** `CreateNode` publishes its event on its own and has only the concurrency test

### Batch 38: 2026-12-27 (23:23 to 23:43), ending with a dialog open and four small leftovers
- **PRs:** #292, #293 (2 code; +258 / -25)
- **Cards closed:** LW-281, LW-269; new: none
- **Decisions:** when the system ends the app while a folder dialog is open, the app shuts down and ends its own process, as Wails would wait
  for the dialog
- **Challenges and reviews:** both approved first time, with three minor findings left open.
  - The real app was run without a window, old and new builds side by side: 9 s and still open against 0.1 s, with the text saved.
  - The unique id scan is now skipped for plain typing. Random edits compared the shortcut with the full scan: no miss in 1150 skipped edits
    (author) and 2422 (reviewer). The reviewer then built by hand one edit that it does miss; no known command produces it.
  - The first real app run mixed the output of both builds and could not be read; it was repeated with one file for each.
- **Effort:** about 20 min of wall-clock time; 4 human prompts; 36 API calls; output 63 k / cache write 0.69 M / cache read 6.4 M
- **Not verified:** the real dialog on Windows and macOS

### Batch 37: 2026-12-27 (22:38 to 23:23), a theme per project and a table that stays in its quote
- **PRs:** #289, #290 (2 code; +468 / -40), #288 (contract)
- **Cards closed:** LW-276, LW-186; new: none
- **Decisions:** the theme belongs to each project, in `.luz-workspace.json`; new projects and the welcome screen follow the system
- **Challenges and reviews:** #289 approved first time; #290 approved three times, as each finding was fixed before the merge.
  - The reviewer measured the real app without a window: the theme selector made the status bar 4 px higher. The fix for that let the page
    scroll by 5 px, which was only seen by measuring again.
  - A mutation survived: nothing tested that saves of the theme wait for each other. The test is now stricter.
  - A test not touched here passed its 5 s limit while the Go race tests ran at the same time; alone it takes 1 s.
- **Effort:** about 45 min of wall-clock time, much of it waiting for macOS machines; 3 human prompts; 49 API calls; output 55 k /
  cache write 0.68 M / cache read 13.4 M
- **Not verified:** the open list of the selector was not looked at; its text sits about 3 px lower than its label

### Batch 36: 2026-12-27 (22:10 to 22:36), closing and reopening a project
- **PRs:** #285, #286 (2 code; +362 / -39)
- **Cards closed:** LW-284, LW-286; new: none
- **Decisions:** none new; saves during a close followed by an open are still forbidden, not protected
- **Challenges and reviews:** 2 of 2 approved first time; 2 nits led to a corrected PR text, 1 of them stays open on purpose.
  - Saves during a reopen: without the fix a stress test lost about 30 % of the accepted ones, with it none. The first version of that test
    reopened without a pause: no save got through and it had to be stopped.
  - A closed project came back in 32 of 32 tries of the reviewer in the real app (rename, then Close within 10 ms), and in none with the fix.
  - A mutation that survived showed a check that was not needed; it was removed.
- **Effort:** about 27 min of wall-clock time; 1 human prompt; 42 API calls; output 50 k / cache write 0.59 M / cache read 7.7 M
- **Not verified:** a second window, which the app does not have yet

### Batch 35: 2026-12-27 (21:46 to 22:08), a flaky Windows test and a faster check of the outputs
- **PRs:** #282, #283 (2 code; +144 / -28)
- **Cards closed:** LW-304, LW-305; new: none
- **Decisions:** none new; the app keeps trying a busy file for 2 s
- **Challenges and reviews:** 2 of 2 approved first time, with 1 nit left as it is.
  - The first proof of the flaky test proved nothing: on Windows the old version passed 50 of 50 runs too. With a shorter retry time, the
    old one failed 50 of 50 and the new one passed them all.
  - The new check of the outputs was compared with the old one on random cases: 3000 by the author and 60000 by the reviewer.
- **Effort:** about 22 min of wall-clock time; 1 human prompt; 30 API calls; output 27 k / cache write 0.78 M / cache read 9.4 M
- **Not verified:** nothing known

### Batch 34: 2026-12-27 (20:50 to 21:36), safe PDF and EPUB exports, and no two profiles on one file
- **PRs:** #279, #280 (2 code; +761 / -462, much of it code moved to a shared file)
- **Cards closed:** LW-302, LW-303; new: LW-304 (a flaky Windows test), LW-305 (a faster check for hundreds of chapters)
- **Decisions:** none new; LW-303 follows the decision of batch 33
- **Challenges and reviews:** 2 of 2 approved first time, with 3 small findings.
  - The four findings of the last review were fixed before the code was shared by the three formats.
  - The reviewer repeated the random tests: 1500 placements and 240 whole exports, each all new or all as before.
  - The first Windows run of #279 failed in a concurrency test of a package the PR does not touch; the second passed.
- **Effort:** about 46 min of wall-clock time, with a pause at the usage limit; 2 human prompts; 39 API calls; output 51 k /
  cache write 0.75 M / cache read 10.1 M
- **Not verified:** a FAT disk; the new message in the app window

### Batch 33: 2026-12-27 (20:32 to 20:49), a failed TeX bundle export leaves the folder as it was
- **PRs:** #276, #277 (2 code; +306 / -10)
- **Cards closed:** LW-182, LW-301; new: LW-302 (the same for PDF and EPUB, with four findings of this review), LW-303 (two profiles
  that write to the same output)
- **Decisions:** of the user, for LW-303: refuse the export and name the profiles in conflict
- **Challenges and reviews:** 2 of 2 approved first time, with 5 findings, none blocking.
  - The reviewer ran 1500 random exports, 1057 of them with a failure at a random unit; all ended in the right state.
  - Its most serious finding came from reading: on a FAT disk the undo could remove the previous zip, as a rename may change the file id.
- **Effort:** about 17 min of wall-clock time; 3 human prompts; 29 API calls; output 39 k / cache write 0.44 M / cache read 5.1 M
- **Not verified:** a FAT disk; a real drag in the app window

### Batch 32: 2026-12-27 (20:21 to 20:32), drag highlights end with the drag and cover the right place
- **PRs:** #274 (1 code; +128 / -33)
- **Cards closed:** LW-219, LW-231; new: LW-301 (an older small flaw in the project tree)
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time, no findings.
  - The place of the highlight cannot be tested in Vitest, which has no layout. The author checked it in headless Firefox, and the reviewer in
    WebKitGTK, the engine of the Linux app, for 48 tab groups.
- **Effort:** about 11 min of wall-clock time; 2 human prompts; 29 API calls; output 25 k / cache write 0.28 M / cache read 7.7 M
- **Not verified:** a real drag in the app window

### Batch 31: 2026-12-27 (20:02 to 20:20), closing the window always waits for the last edits
- **PRs:** #272 (1 code; +74 / -8); #271 (contract)
- **Cards closed:** LW-225
- **Decisions:** one new event, `app:close-guard-query`; the reset on a reload was left out, as nothing in the app reloads the window
- **Challenges and reviews:** 1 of 1 approved first time, no findings.
  - The bug depends on timing, so it was found and proved in the source of Wails, not in the running app. The reviewer ran all 20 orders of
    the events against the real app object.
  - The contract was merged after the verdict, as decided in batch 27, and needed no second PR.
- **Effort:** about 18 min of wall-clock time; 3 human prompts; 32 API calls; output 26 k / cache write 0.30 M / cache read 7.4 M
- **Not verified:** the fix in the app window

### Batch 30: 2026-12-27 (19:43 to 20:01), comments and encoded line ends no longer hide code from the safety check
- **PRs:** #269 (1 code; +42 / -11)
- **Cards closed:** LW-300, LW-299
- **Decisions:** `^^M` as a character in a custom preamble is an error, with a rare macro idiom as the accepted cost (D-21)
- **Challenges and reviews:** 1 of 1 approved first time; its two small findings were fixed in the same PR and reviewed again.
  - The reviewer ran main and the branch on 13,067 real .tex files. That showed 15 false alarms on `^^A` inside comments, which generated
    sources had not shown.
- **Effort:** about 18 min of wall-clock time; 2 human prompts; 32 API calls; output 30 k / cache write 0.40 M / cache read 8.4 M
- **Not verified:** the check in the app window

### Batch 29: 2026-12-27 (19:08 to 19:43), two false alarms of the preamble safety check are gone
- **PRs:** #267 (1 code; +209 / -29)
- **Cards closed:** LW-129, LW-121; new: LW-299, LW-300 (two older gaps in the same check)
- **Decisions:** the `|` is allowed only in column specifications, not everywhere as LW-121 asked; the reviewer agreed (D-21)
- **Challenges and reviews:** 1 of 1 approved in the second review.
  - Review 1 found a real hole: a comment before the command made a pipe filename look like a table column. The author's tests and
    mutations had not shown it.
  - Fixing it showed that an encoded line end (`^^M`) hides code in the same way, also on main.
  - The reviewer compared main and the branch over 9 million generated sources, and so found the second older gap.
  - A typing mistake in a command opened a shell that waited for input, and cost over 3 minutes.
- **Effort:** about 34 min of wall-clock time; 2 human prompts; 43 API calls; output 58 k / cache write 0.77 M / cache read 8.9 M
- **Not verified:** the check in the app window

### Batch 28: 2026-12-27 (18:49 to 18:56), the empty-title warning is true in every format
- **PRs:** #265 (1 code; +5 / -4)
- **Cards closed:** LW-298
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time, no findings.
  - The first new wording still implied an entry in the table of contents, which a PDF does not have for the deeper levels. It was changed
    before the PR.
  - The reviewer tried 72 empty headings in PDF and EPUB.
- **Effort:** about 7 min of wall-clock time; 1 human prompt; 14 API calls; output 7 k / cache write 0.24 M / cache read 3.9 M
- **Not verified:** the message in the app window

### Batch 27: 2026-12-27 (17:57 to 18:48), wrong or empty chapter titles are found before the export
- **PRs:** #262 (1 code; +215 / -43); #261 and #263 (contract)
- **Cards closed:** LW-146
- **Decisions:** none new; D-50 already gave the code
- **Challenges and reviews:** 1 of 1 approved first time.
  - A trial through the real pipelines showed that the check alone would not be enough: the TeX assembler failed first and the report was
    lost. The runner now stops before it.
  - The trial also showed that the EPUB has the same two problems, so the checks are for every format.
  - The contract PR was merged before its review ended, and a wording finding needed a second one (#263). Next time: ask for the merge after
    the verdict.
  - The macOS job had no machine three times; this took most of the batch.
- **Effort:** about 51 min of wall-clock time, about 45 of them waiting for a Mac; 3 human prompts; 42 API calls; output 36 k / cache write 0.75 M / cache read 10.0 M
- **Not verified:** the findings in the app window

### Batch 26: 2026-12-27 (17:46 to 17:55), lists too deep for LaTeX are found before the export
- **PRs:** #259 (1 code; +386 / -5); #258 (contract, D-50)
- **Cards closed:** LW-151
- **Decisions:** D-50, by the user: one preflight code, PF-STR-008, for text structures LaTeX refuses; LW-146 will use it too
- **Challenges and reviews:** 1 of 1 approved first time.
  - The limits were measured before the proposal (21 cases, 3 classes), so the decision had facts to stand on: verses and quotes count,
    epigraphs do not, and a table goes on with the count of the list around it.
  - A smoke test compares the rule with real LaTeX instead of repeating the rule's own numbers.
  - The reviewer compared the rule with the emitter on 300,000 random documents and found two rare cases with nearly empty verse
    paragraphs (noted on LW-146).
- **Effort:** about 9 min of wall-clock time, with the user's decision; 3 human prompts; 32 API calls; output 41 k / cache write 0.21 M / cache read 6.6 M
- **Not verified:** the finding in the app window

### Batch 25: 2026-12-27 (17:35 to 17:45), TeX errors with accents are whole
- **PRs:** #256 (1 code; +50 / -60)
- **Cards closed:** LW-297
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time.
  - The defect came from writing, in batch 24, a second copy of a rule that the code already had, with one case missing. Now there is one copy.
  - The reviewer compared the old and new code on 400,000 random logs: the only differences were the accent case that the card asked for.
- **Effort:** about 10 min of wall-clock time; 1 human prompt; 13 API calls; output 12 k / cache write 0.03 M / cache read 3.0 M
- **Not verified:** the log section in the app window

### Batch 24: 2026-12-27 (17:23 to 17:34), the export says why TeX failed
- **PRs:** #254 (1 code; +203 / -2)
- **Cards closed:** LW-296
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time.
  - The payload had carried the end of the log for a long time, but no screen showed it. It was found by looking at another card's result
    from the author's side (LW-148).
  - Putting log text in the message needed the log's own path redaction as well. The reviewer tried 33 messages and found no leak.
  - The reviewer also found that LuaTeX breaks lines with accents early, so such a message can be cut (LW-297).
- **Effort:** about 10 min of wall-clock time; 1 human prompt; 20 API calls; output 26 k / cache write 0.43 M / cache read 3.9 M
- **Not verified:** the log section in the app window

### Batch 23: 2026-12-27 (16:55 to 17:21), the export names the font that stopped it
- **PRs:** #252 (1 code; +217 / -1); also #250, the change to references/04 left by batch 22
- **Cards closed:** LW-148, and LW-230, which LW-291 had already solved
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time.
  - The card asked for a check before the export, with the list of system fonts. A trial through the real export showed that the list is wrong:
    DejaVu Sans is installed, but the isolated run cannot read it. The message now comes from the engine's own error.
  - The trial also showed that the panel hides the reason of every other TeX error (LW-296).
  - The macOS job had no machine the first time; the repeat passed.
- **Effort:** about 26 min of wall-clock time, most of it waiting for a Mac and the review; 1 human prompt; 24 API calls; output 26 k / cache write 0.83 M / cache read 6.5 M
- **Not verified:** the message in the app window; the font behaviour on Windows and macOS

### Batch 22: 2026-12-27 (16:30 to 16:52), files read by a custom preamble reach the export
- **PRs:** #249 (1 code; +809 / -31)
- **Cards closed:** LW-158
- **Decisions:** none new; the change to references/04 goes to the owner in its own PR
- **Challenges and reviews:** 0 of 1 approved first time.
  - The card asked only to copy the files. Copying alone would have let unchecked TeX run, as the safety rules read only the preamble itself.
  - A real run showed that a project file named `luaotfload-main.lua` runs inside LuaLaTeX, so only known file types are copied.
  - The rejection was for a real hole: a file copied as an image or a bibliography could be read as TeX by `\InputIfFileExists` and others,
    and its Lua ran. The reviewer proved it with a real TeX run. The fix also closed the same hole that main had through images of the text.
  - What is left (the `import` package) is card LW-295.
- **Effort:** about 22 min of wall-clock time; 1 human prompt; 47 API calls; output 74 k / cache write 0.40 M / cache read 9.2 M
- **Not verified:** the export from the app window; a real project with a preamble split into files

### Batch 21: 2026-12-27 (13:19 to 13:49), the LuaLaTeX font cache is stored on macOS 15
- **PRs:** #247 (1 code; +189 / -20)
- **Cards closed:** LW-292
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time.
  - macOS 15 does not rename a read-only directory, so the cache was rebuilt on every export.
  - A trial on three Macs of GitHub showed that the cause is the system version, not Intel against Apple.
  - With a real TeX on macOS 15 Intel, the second export went from 13.0 s to 3.8 s.
  - The fix makes the top directory writable for a moment, only there; a crash in between leaves an entry that is discarded.
  - The review found that the regular CI, which has no macOS 15, would not notice the fault coming back (LW-294).
- **Effort:** about 30 min of wall-clock time, much of it waiting for Macs; 1 human prompt; 27 API calls; output 31 k / cache write 0.51 M / cache read 5.6 M
- **Not verified:** the export from the app window on a Mac

### Batch 20: 2026-12-27 (12:51 to 13:10), exports wait for a file in use on Windows
- **PRs:** #245 (1 code; +374 / -28)
- **Cards closed:** LW-293
- **Decisions:** none new
- **Challenges and reviews:** 0 of 1 approved first time.
  - The rejection was for a test that failed only on Windows: the system check refused `a:b.png` before ours gave the reason.
    The author would have seen no difference, but main would have turned red. The three nits of the review were fixed too.
  - The tests that hold an output file open passed on the first Windows run.
  - The most useful change is a message: an output open in another program was a generic internal error before.
  - Evicting an entry of the font cache is not retried, on purpose, because a run may be reading it.
- **Effort:** about 19 min of wall-clock time; 1 human prompt; 35 API calls; output 37 k / cache write 0.43 M / cache read 8.1 M
- **Not verified:** a real PDF viewer, virus scanner or sync client; the plugin and font cache renames with a file in use

### Batch 19: 2026-12-27 (10:05 to 12:31), Go tests pass on Windows
- **PRs:** #243 (1 code with a CI change; +275 / -108)
- **Cards closed:** LW-291
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time, and escalated because it changes `.github/**`.
  - The first run on the branch cut the Windows failures from 124 to 2; both were tests that depended on timing.
  - Most causes were in the tests: Linux paths, and folders removed while the project was still open.
  - Five faults were in the app: saving over a file in use (also with concurrent writers), symlink loops, a file used
    as a folder, reserved names and replacing a read-only copy.
  - The list of known failures is gone, so any test that fails on Windows now turns main red.
  - macOS jobs were cancelled more than once because GitHub had no machine; such a run is repeated, not counted as passed.
  - The review found one minor point and three nits, all fixed; two older points became LW-293.
- **Effort:** about 2 h 26 min of wall-clock time, much of it waiting for the runs and the user; 2 human prompts; 53 API calls; output 54 k / cache write 0.48 M / cache read 11.3 M
- **Not verified:** the app window on Windows, a real virus scanner or sync client that holds a file

### Batch 18: 2026-12-26 (00:28 to 01:22, UTC), PDF export works on macOS
- **PRs:** #241 (1 code with an ADR change; +111 / -44)
- **Cards closed:** LW-290
- **Decisions:** TeX runs without a memory limit on macOS, which refuses it (user; ADR-0002 §5, D-36)
- **Challenges and reviews:** 1 of 1 approved first time, and escalated because it changes an ADR and the CI.
  - Before the change all three TeX engines failed on macOS; after it the whole export makes its PDFs there.
  - The proof ran on two Macs of GitHub, Apple and Intel, where a throwaway branch installed a real TeX.
  - The review found a wrong claim of the author: a macOS job reported as passed had been cancelled without running.
    The full CI was then run on the branch before the merge.
  - The trial showed a new problem: on macOS 15 the font cache is never stored, so exports are slower (LW-292).
- **Effort:** about 54 min of wall-clock time, with waits for the runs and the user; 2 human prompts; 48 API calls; output 48 k / cache write 0.27 M / cache read 9.7 M
- **Not verified:** the export from the app window on a Mac, a document that uses up the memory there

### Batch 17: 2026-12-25 (22:29 to 23:17), automatic checks on GitHub
- **PRs:** #239 (1 infrastructure; +154 / -0)
- **Cards closed:** LW-004
- **Decisions:** Windows and macOS are checked only on main (user)
- **Challenges and reviews:** 0 of 1 approved first time: escalated, as `.github/**` is always merged by the user, with two minor findings, both fixed.
  - The first run on macOS showed that every PDF export should fail there: the system refuses the memory limit (LW-290).
  - On Windows the app builds, but the Go tests of six packages fail; most causes are in the tests (LW-291).
  - Packages with known failures run without blocking, and every other package blocks, so a red main means something new.
  - The review found that an empty list of known failures, the goal of both cards, would have switched the check off.
  - A broken test on a throwaway branch proved that the checks turn red.
- **Effort:** about 48 min of wall-clock time, with waits for the runs and the user; 2 human prompts; 41 API calls; output 42 k / cache write 0.54 M / cache read 12.0 M
- **Not verified:** a PDF export with a real TeX on macOS, a pull request from a fork

### Batch 16: 2026-12-25 (22:21 to 22:29), unsaved composition changes are kept
- **PRs:** #237 (1 code; +228 / -66)
- **Cards closed:** LW-285
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time.
  - In the real app the changes were lost on changing section, closing the tab and closing the project; now they stay.
  - Checking the quit path showed the same loss for export profiles and typesetting defaults; one question covers all.
  - Keeping the draft created a new risk, exporting the older saved compositions unnoticed, so the export now waits.
  - An old test passed only because the draft was lost with its editor; it was changed on purpose.
  - The review found three nits, one of them a contract wording that speaks only of text (LW-289).
- **Effort:** about 8 min of wall-clock time; 1 human prompt; 15 API calls; output 26 k / cache write 0.33 M / cache read 3.8 M
- **Not verified:** Windows and macOS, a composition removed in a second window

### Batch 15: 2026-12-25 (22:07 to 22:17), no false conflict after reopening the project
- **PRs:** #235 (1 code; +158 / -1)
- **Cards closed:** LW-282
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time.
  - In the real app no edit made after a reopen was saved before the change; now all are, without a conflict.
  - The first version passed every test but still gave a false conflict to text typed 6 to 10 ms after the click.
    Typing at many moments in the real app showed it; the editors now stay blocked until the chapters are loaded.
  - The review measured what that wait costs: 26 ms with 42 chapters, but no time limit if one never answers (LW-288).
- **Effort:** about 10 min of wall-clock time; 1 human prompt; 17 API calls; output 26 k / cache write 0.29 M / cache read 3.4 M
- **Not verified:** Windows and macOS, a second window on the same project, the native folder dialog

### Batch 14: 2026-12-25 (21:56 to 22:06), closing and switching projects from the window
- **PRs:** #233 (1 code; +118 / -4)
- **Cards closed:** LW-283
- **Decisions:** the user approved "Open project…" and "Close project" in the status bar
- **Challenges and reviews:** 1 of 1 approved first time.
  - A small change (two buttons) made earlier work reachable, and with it a known bug: opening the open project
    again gives a false conflict (LW-282, now next).
  - A look at the page at a narrow width showed a long title pushing the bar out of the window; no test had.
  - The review in the real app found what the switch guards still miss: unsaved composition changes are dropped
    silently (LW-285), and a late event can bring a closed project back in the window (LW-286). Also LW-287.
- **Effort:** about 10 min of wall-clock time; 1 human prompt; 17 API calls; output 24 k / cache write 0.20 M / cache read 3.2 M
- **Not verified:** Windows and macOS, choosing a folder in the native dialog

### Batch 13: 2026-12-25 (21:44 to 21:55), opening the current project again
- **PRs:** #231 (1 code; +201 / -24)
- **Cards closed:** LW-279
- **Decisions:** none new
- **Challenges and reviews:** 1 of 1 approved first time.
  - In the real app with a broken project file, text typed after a failed reopen was lost before and is saved now.
  - Under stress, 161 to 193 saves per run failed during reopens on main, and none after the change.
  - The real app also showed a false conflict after a successful reopen, which unit tests had not: LW-282.
  - **Late finding on priorities:** no control in the window closes or opens a project while one is open. Four
    cards of switch rules (LW-213, LW-217, LW-277, LW-279) had been worked on, tested and reviewed without anyone
    noticing that the author cannot reach them. Parked as LW-283, to do next. Other findings: LW-284.
- **Effort:** about 11 min of wall-clock time; 1 human prompt; 21 API calls; output 35 k / cache write 0.53 M / cache read 4.2 M
- **Not verified:** Windows and macOS, an export running during a reopen

### Batch 12: 2026-12-25 (21:24 to 21:43), ending the app from outside
- **PRs:** #229 (1 code, with a contract change; +131 / -3)
- **Cards closed:** LW-280
- **Decisions:** the user chose that the app does not ask on SIGTERM: it saves what it can and ends. 06-ipc amended
- **Challenges and reviews:** 0 of 1 approved first time; approved on the second pass.
  - The author ran the real app with the reviewer's driver from batch 11: 7 cases, all ended. The reviewer sent the
    signal at other moments after launch and found a gap: between 60 and 200 ms it was lost in 6 of 6 runs, and
    the app later quit without asking and lost text. After the fix, 26 of 26 runs ended, in at most 1.5 s.
  - The reviewer corrected a claim of their own: main could also stay open after an early signal.
  - A false alarm: a frozen case looked stuck, but the app had ended and only the test compositor was left.
  - Parked as LW-281: SIGTERM while a folder dialog is open, which main had before.
- **Effort:** about 19 min of wall-clock time; 2 human prompts; 29 API calls; output 34 k / cache write 0.38 M / cache read 8.0 M
- **Not verified:** Windows and macOS, a real logout, a minimised window on Wayland, a signal during a TeX export

### Batch 11: 2026-12-25 (20:58 to 21:14), quitting with unsaved text
- **PRs:** #227 (1 code, with a contract change; +575 / -142)
- **Cards closed:** LW-278
- **Decisions:** the user chose that the app asks before quitting loses text. 06-ipc amended: the window answers
  a held close with `app:close-ready` or `app:close-held`, and no longer quits by itself
- **Challenges and reviews:** 1 of 1 approved first time; two of the four findings were fixed before the merge.
  - Reading the old code showed a second loss: another click on the close button skipped the saving.
  - First time a reviewer ran the real app: a production build in a headless compositor, with the folder dialog
    replaced and a read-only folder to make saves fail. 10 cases, all as designed.
  - That run found what the unit tests could not: with unsaved text, SIGTERM (a logout, for example) no longer
    ends the app. Parked as LW-280, with a question that may be invisible in a minimised window.
  - A gap of a few instructions in the 5 s limit: 3 wrong quits in 200,000 runs before the fix, 0 after.
- **Effort:** about 16 min of wall-clock time; 2 human prompts; 32 API calls; output 55 k / cache write 0.36 M / cache read 6.9 M
- **Not verified:** Windows and macOS, a real logout, quitting with a folder dialog or an export open

### Batch 10: 2026-12-25 (20:16 to 20:43), text lost between windows and on closing
- **PRs:** #224 and #225 (2 code, one with a contract change; +289 / -45)
- **Cards closed:** LW-272, LW-277
- **Decisions:** D-44 amended by the user: Keep mine writes only over the version known at the click, and asks
  again when there is a newer one
- **Challenges and reviews:** 1 of 2 approved first time.
  - #224: in 12,000 random runs, the old Keep mine wrote 414 times over a version the author did not know of; the
    new one never did. But a save that can be refused opened a new gap: closing the tab right after Keep mine
    lost the author's text. The author's random test never closed a tab; the reviewer's did, and found it.
  - #225: in 25,000 random runs with failures, no text was lost after a failed save. Before, 402 were lost with
    the project and 55 with a closed tab.
  - The reviewer corrected an earlier test of theirs, in which timers of one run fired in the next.
  - Findings were parked as LW-278, which needs a decision of the user on quitting, and LW-279. LW-279 is partly
    a consequence of #225: without a project open in Go, the author can only quit.
- **Effort:** about 27 min of wall-clock time; 3 human prompts; 59 API calls; output 92 k / cache write 0.48 M / cache read 13.8 M
- **Not verified:** the running app, two real windows, a full disk

### Batch 9: 2026-12-25 (19:43 to 20:02), follow-ups of batch 8
- **PRs:** #222 (1 code; +182 / -19)
- **Cards closed:** LW-274, and LW-275 without a code change
- **Decisions:** none new. LW-272 still waits for a decision of the user on D-44
- **Challenges and reviews:** 0 of 1 approved first time; approved on the second pass.
  - #222: the fix for a selected list also widened the selection when a footnote was selected, so the next key
    deleted the paragraph. The author's 6,000 random documents missed it: they checked attributes, text and
    undo after the command, not the selection it left. The reviewer typed after it, and found it.
  - LW-275: in 20,000 random runs, a saved document differed from the disk only after a failed reload that
    showed an error (104 runs). The first version of that test gave false alarms, because it numbered every
    event 0 and the app drops repeated events.
  - One finding that was there before was parked as LW-276.
- **Effort:** about 19 min of wall-clock time; 1 human prompt; 31 API calls; output 52 k / cache write 0.20 M / cache read 5.2 M
- **Not verified:** the running app

### Batch 8: 2026-12-25 (19:22 to 19:37), follow-ups of batch 7
- **PRs:** #219 and #220 (2 code; +147 / -9)
- **Cards closed:** LW-271, LW-273
- **Decisions:** none new. LW-272 waits for a decision of the user on D-44
- **Challenges and reviews:** 2 of 2 approved first time.
  - #219: in 20,000 random runs, text typed after the last Load theirs was never lost. Before, it was lost in
    1,585 runs.
  - #220: the card named two ways to lose the anchor of a block. Reproducing them showed a third, easier to
    reach: typing "# " at the start of a paragraph. One of the two came from a TipTap plugin that takes a
    document of empty blocks for one just deleted.
  - Findings were parked as LW-274 and LW-275. LW-274 holds a leftover of LW-273: a list selected as a whole
    still loses the anchors.
- **Effort:** about 15 min of wall-clock time; 1 human prompt; 22 API calls; output 47 k / cache write 0.20 M / cache read 3.2 M
- **Not verified:** the running app, two real windows, an EPUB reader

### Batch 7: 2026-12-25 (14:44 to 15:02), follow-ups of batch 6
- **PRs:** #214 to #217 (4 code; +285 / -87)
- **Cards closed:** LW-266, LW-267, LW-268, LW-270
- **Decisions:** none new
- **Challenges and reviews:** 4 of 4 approved first time.
  - #214: the new test for table margins also showed that a table inside a table cell broke the PDF. Both are
    fixed. The first push still had failing tests, corrected before the review. The reviewer compiled 112
    combinations of document, preamble and TeX engine.
  - #217: on 13,909 random block changes, all 537 refused ones left the document alone. Before, 457 of 571
    refused ones changed it.
  - #216: 60,000 random runs of two windows never left editor and disk apart.
  - Checks of three cards run at the same time shared one backup file and mixed up their sources. The changes
    were rebuilt from a script, the tool was fixed, and most checks were run again.
  - Findings that were there before were parked as LW-271 to LW-273. LW-271 can lose typed text.
- **Effort:** about 18 min of wall-clock time; 1 human prompt; 32 API calls; output 62 k / cache write 0.29 M / cache read 6.8 M
- **Not verified:** the running app, two real windows, an EPUB reader or checker

### Batch 6: 2026-12-25 (13:25 to 14:16), tables and safer windows
- **PRs:** #208 to #212 (5 code, one of them with a new row in ADR-0001; +1218 / -154)
- **Cards closed:** LW-251, LW-256, LW-263, LW-264; LW-255 and LW-259 with #212, which the owner merges
- **Decisions:** `@tiptap/extension-table` added to the dependency register. The card named four table
  packages; three were left out because they only bring attributes the contract does not have.
- **Challenges and reviews:** 4 of 5 approved first time.
  - #212: the first review found that changing the block type with a whole cell selected lost the block's
    anchor and role, after the author's own tests and a try in a real browser had passed. It also found
    errors on stored tables with uneven rows. The first fix for those put columns in the wrong place, so
    the rows are now evened when the chapter loads. The second review tried 5,234 selections with 23 edits each.
  - #211: the reviewer compared the save and export checks on 300,000 random links; they always agreed.
  - #208: 3 of 1,500 random orders of two windows still ended apart, against 55 before (parked as LW-268).
  - Other findings were parked as LW-266, LW-267, LW-269 and LW-270. LW-270 loses data and was there before.
- **Effort:** about 51 min of wall-clock time; 1 human prompt; 70 API calls; output 155 k / cache write 0.68 M / cache read 16.2 M
- **Not verified:** the running app (the table card asks for it), two real windows, a table in a PDF with the app's preamble

### Batch 5: 2026-12-25 (06:09 to 07:20), safer load, create and log handling
- **PRs:** #202 to #206 (5 code; +1015 / -181)
- **Cards closed:** LW-143, LW-218, LW-253, LW-254, LW-262
- **Decisions:** none new.
- **Challenges and reviews:** 4 of 5 approved first time.
  - #205 (hiding folder paths in the TeX log) was rejected three times, the last time for its text only. Real
    logs showed a leak the card did not know of: TeX breaks long lines inside a path. The first review found
    that the fix missed LuaTeX, which breaks earlier before an accented letter.
  - #205: two versions of the fix took quadratic time on some lines. A test caught one and the review the
    other; a random search then found more slow patterns. The rare paths that still show are listed in the PR.
  - #206: the reviewer ran 40 rounds of 8 processes creating the same project; one won each time.
  - Smaller findings were parked as LW-264 and LW-265.
- **Effort:** about 71 min of wall-clock time; 1 human prompt; 83 API calls; output 148 k / cache write 1.07 M / cache read 18.1 M
- **Not verified:** the running app, the system clipboard, hot updates in development, real logs from Windows or macOS

### Batch 4: 2026-12-25 (05:39 to 06:06), export checks and pasted anchors
- **PRs:** #196 to #200 (5 code; +956 / -155)
- **Cards closed:** LW-179, LW-226, LW-258, LW-260, LW-261
- **Decisions:** none new. A project with no text is no longer exported as a title page alone; it fails with
  "nothing to export".
- **Challenges and reviews:** 5 of 5 approved first time.
  - #197: the failing opt-in test showed only half of the problem. A chapter just created in the app holds an
    empty paragraph, so the check for blank chapters that already existed never matched it.
  - #198: three mutation checks looked caught only because the new test did not compile; they were run again.
  - #199: the reviewer compared the save, export and form checks on 18,356 patterns in three formats.
  - #200: the reviewer made 2,022 pastes between chapters. They found an older bug in pasting part of a
    nested list (parked as LW-262).
- **Effort:** about 27 min of wall-clock time; 1 human prompt; 53 API calls; output 93 k / cache write 0.53 M / cache read 11.4 M
- **Not verified:** the running app, pasting through the system clipboard, "Show in folder" on each operating system

### Batch 3: 2026-12-20 (19:59 to 20:28) and 2026-12-25 (05:11 to 05:36), editor ids and export fixes
- **PRs:** #187 to #193 (6 code, 1 contract; +1085 / -95). Contract PR #194 was merged later.
- **Cards closed:** LW-132, LW-149, LW-152, LW-154, LW-185, LW-220, LW-257
- **Decisions:** none new. #187 added two existing packages to the package map.
- **Challenges and reviews:** 6 of 6 approved first time.
  - #188: Enter over a selection of several blocks failed in quotes, containers and lists (about 4,000 of 21,686
    selections tried). The first sweeps looked clean only because the test runner hid their output.
  - #189: the memoir class had never compiled with the default options; the fix is one line per spacing.
  - #190: the review found that a note-only chapter still fails in memoir, as it did before (parked as LW-260).
  - A TeX test outside the normal gates was found failing on main (parked as LW-261).
- **Effort:** about 54 min of wall-clock time in two sessions; 3 human prompts; 106 API calls; output 146 k / cache write 1.37 M / cache read 20.7 M
- **Not verified:** the running app, "Show in folder" on each operating system

### Batch 2: 2026-12-20 (13:44 to 18:39), the nine pending decisions
- **PRs:** #176 to #185 (9 code, 1 contract; +3065 / -347)
- **Cards closed:** LW-187, LW-189, LW-190, LW-194, LW-195, LW-210, LW-238, LW-240, LW-246; also LW-257
  item 1, and LW-214 (its contract PR #127 was merged in batch 1)
- **Decisions:** the owner settled all nine at once from a short list of options:
  - D-43: the PDF language follows the project language
  - D-44: revision check between windows
  - D-45: export contract (batch-finished event, relative paths)
  - D-46: detect TeX engines again without a restart
  - D-47: keep unknown attributes, refuse unsafe integers
  - D-48: WebP in EPUB
  - D-49: closed set of tab kinds
- **Challenges and reviews:** 6 of 9 approved first time.
  - #182: a preflight message could still leak an absolute path (1 rejection).
  - #184: one write path skipped the integer check (1 rejection).
  - #185: Enter in the editor duplicated anchors, and the first two fixes left or added other duplications
    or changes (2 rejections). The last review pressed Enter 15,172 times over 150 random documents.
  - D-43 was corrected after it was written (`german` to `ngerman`, the current orthography).
- **Effort:** about 4 h 55 min of wall-clock time, of which about 3 h 40 min was a pause at the usage limit;
  4 human prompts, plus 1 to resume; 226 API calls; output 352 k / cache write 2.34 M / cache read 41.6 M
- **Not verified:** the running app, "Show in folder" on each operating system, two real windows at once

### Batch 1: 2026-12-20 (12:52 to 13:44), D-42 and the parked cards
- **PRs:** #166 to #175 (8 code, 1 contract, 1 ADR; +1098 / -104). The older contract and ADR PRs #127,
  #128 and #152 were merged at the start and are not in the line count.
- **Cards closed:** LW-105, LW-110, LW-113, LW-115, LW-122, LW-123, LW-248, LW-252
- **Decisions:**
  - D-42 (#166): PDFs open with a title page made from the project title and authors, on by default.
  - ADR-0001 amended (#175): `golang.org/x/text` is imported only by `internal/platform/textfold`.
- **Challenges and reviews:** 5 of 8 approved first time.
  - #170: escalated because the new code imported `x/text` directly, against ADR-0001. The code moved to the
    shared wrapper, and #175 recorded it.
  - #172: no defect found, but it changed `.claude/**`, which the reviewer may not merge. The owner approved it
    together with #166 and #175.
  - #174: rejected once, because parts of real Go stack traces reached the user, redaction took quadratic time on a
    crafted project file, and some paths were no longer redacted.
  - #171: validating deeply nested documents used O(d²) memory (876 MB at depth 8,000); nesting is now capped at 128.
- **Effort:** about 52 min of wall-clock time; 2 human prompts; 293 API calls;
  output 211 k / cache write 1.63 M / cache read 43.4 M
- **Not verified:** the running app

### Baseline: 2026-12-06 to 2026-12-20 12:52, everything before batch 1
Totals only; the per-PR detail is on GitHub and in `decisions.min.md`.
- **PRs:** 162 merged, the first opened on 2026-12-06
- **Effort:** 9,499 API calls (3,739 by subagents); output 8.13 M / cache write 41.4 M / cache read 1.42 G
