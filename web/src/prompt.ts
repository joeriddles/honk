// The PR fields that the rebase prompt uses.
export type PromptPR = {
  repo: string;
  number: number;
  title: string;
  url: string;
  stack?: { position: number; size: number };
};

// rebasePrompt tells a coding agent to rebase a PR and fix its merge
// conflicts. The agent asks the user to review a hard conflict and fixes the
// rest without a stop.
export function rebasePrompt(pr: PromptPR): string {
  const stack = pr.stack
    ? `The PR is ${pr.stack.position} of ${pr.stack.size} in a gh stack.`
    : "Run `gh stack view` to see if the PR is part of a gh stack.";
  return `Rebase ${pr.repo}#${pr.number} ("${pr.title}") onto its base branch and fix its merge conflicts.
PR: ${pr.url}

1. Go to the local clone of ${pr.repo}. Fetch the remote and check out the PR branch.
2. ${stack}
   - In a stack: run \`gh stack rebase\`. On a conflict, fix it, stage the files and run \`gh stack rebase --continue\`. Then run \`gh stack push\` to update each branch and PR in the stack.
   - Not in a stack: rebase the branch onto the latest base branch. Then push with \`git push --force-with-lease\`.
3. Sort each conflict before you fix it:
   - Trivial: imports, formatting, lock files, generated files, or both sides add unrelated lines. Fix it yourself and do not ask me.
   - Non-trivial: the two sides change the same logic, or your fix changes behavior. Stop before you continue the rebase. Show me both sides and your proposed fix, and wait for my review.
4. Before you push, run the build and the tests that apply to the changed files. If they fail because of the rebase, fix them. If the fix changes behavior, ask me first.
5. If you did not need my review, do all the steps without a stop. At the end, tell me which conflicts you fixed and how.
`;
}
