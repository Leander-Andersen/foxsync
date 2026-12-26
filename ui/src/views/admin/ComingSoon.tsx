import { Empty, PageHead } from "../../ui";

/** A page whose feature is not built yet. It has an address but no menu entry. */
export function ComingSoon({ title }: { title: string }) {
  return (
    <>
      <PageHead title={title} />
      <Empty title="Coming in 0.13" />
    </>
  );
}
