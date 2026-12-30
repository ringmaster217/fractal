The code review passed. Prepare the pull request; fctl pushes and opens it when
you finish.

1. Remove the working plan: `git rm -r -q .factory-run` and commit. Change
   nothing else. make check and the review have already run, so any other edit
   would reach the pull request unchecked.
2. In `result.json`, set `pr.title` to a short description of the change,
   including the plan.md task number if there is one.
3. Set `pr.body` to a report a person can review from: what was built, how it
   was tested, decisions the person made at the gate, assumptions and
   deviations from the plan or the design doc, and anything left open. Take
   these from the earlier stages' results and the diff against `origin/main`.
   Do not claim a check that none of them reports.
