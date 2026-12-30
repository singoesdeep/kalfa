# 0372. A research document is read as CommonMark would, and where that is in doubt the text needs a citation

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context

The citation gate needs to know what is a paragraph, a list item, a table row
and a quotation, without a markdown library. The task fixes the rules for each
but not where one ends: lazy lines, underlined headings, paragraphs inside list
items, tables whose columns do not add up. A misreading in one direction lets
an unsupported claim through unseen; in the other it asks the researcher for a
citation too many.

## Decision

`internal/research` reads lines by hand, following CommonMark and GitHub's
tables, with these choices:

- A paragraph set off by a blank line inside a list item is a paragraph of its
  own and needs its own citation.
- A line after `> ` text, without a `>`, belongs to the quotation, as it does
  when rendered.
- An underlined heading counts, `Sources` over dashes included, but only over a
  single line. CommonMark makes a heading of a whole paragraph above `---`; here
  that is a paragraph and a rule, so a forgotten blank line hides no claim.
- A row with a `|` above a delimiter row begins a table even when their columns
  differ in number.
- Citations in headings, table headers and Notes are optional, but they need a
  source and count as citing it.
- In `## Sources` every line is a source or a problem; code and comments have no
  meaning there. After an unclosed fence or comment the rest of the document is
  hidden, and the message about the missing section says where it was opened.
- Lists nested deeper than 100 are read as text.

## Consequences

- What the gate checks is what a reader of the rendered document sees, and the
  exceptions only ever ask for more.
- The reader is our own: block HTML other than comments is prose to it, and
  blocks inside a quotation are not told apart, except for fenced code.
- A researcher may be asked for a citation where a person would not want one, on
  a linking sentence for example. The way out is to end it in `:` before a list,
  or to remove it.

## Alternatives considered

- **A markdown library**: exact, but the task allows no new dependency.
- **Splitting at blank lines only**: far smaller, but one citation would cover a
  whole list or table.
- **CommonMark to the letter**: an uncited paragraph directly above `---` would
  be exempt as a heading.
