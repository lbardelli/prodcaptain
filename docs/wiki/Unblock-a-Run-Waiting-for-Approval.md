<img src="images/contracts.png" alt="Contracts. The documents you approve, and that agents have to follow." width="880">

# Unblock a Run Waiting for Approval

[Home](Home.md) › Contracts

A run is blocked on approval when its issue cites a contract document whose current text you haven't approved. The run did nothing wrong. It is waiting for you to agree on the rules it would follow.

## Do it

1. Open the run. The blue button says **Review and approve *n* documents**.
2. Read the diffs. They compare the document with the last version you approved.
3. **Read the blocked issue again.** Does it still make sense with this text?
4. Press **Approve this version**.

The blocked run then checks again and continues by itself.

At the command line:

```sh
prodcaptain status <run>
prodcaptain run approve-contracts for=<run>
```

The second command opens a gate with exactly the documents that block the run. Its `status` prints the approve command.

## If the document changed and you didn't expect it

Find out why before approving. Common causes:

| Cause | What to do |
| --- | --- |
| A pull request changed it as part of a delivery | Read that pull request. If you agree, approve |
| Someone edited it by hand | Ask, then approve or restore |
| You pulled the base branch | Same as the two above |
| You have an old approval, or none on this Mac | Approve after reading the whole document |

## If the button says something else

| Button | Meaning |
| --- | --- |
| **Open its gate**, **Open the review** | Another run already asks you to approve this document. Approve there, then resume this run |
| **Review and approve … in *project*** | Another project holds the contracts. The button opens it |
| **Resume** | Nothing needs approval any more. Resume, and the run checks again |

## When approval doesn't solve it

- **The file is gone.** Restore it, then resume.
- **It changed while the agent was working.** The agent followed the older text, so approving the new one wouldn't make its work correct. The run says to restore the document. Or abandon the run, approve, and start again.

> [!CAUTION]
> Don't approve only to make a run move. The run will do what the document says, and so will every later one.

## Next

[Follow a Run](Follow-a-Run.md).
