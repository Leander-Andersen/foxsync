import { Fragment } from "preact";

/** An email address that wraps after its "@" and dots when it does not fit, not in the middle of a word. */
export function Email({ value }: { value: string }) {
  return (
    <span class="email">
      {value.split(/(?<=[@.])/).map((part, i) => (
        <Fragment key={i}>
          {i > 0 && <wbr />}
          {part}
        </Fragment>
      ))}
    </span>
  );
}
