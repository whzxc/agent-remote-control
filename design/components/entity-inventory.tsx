import { Frame } from "adg";
import { Card } from "./card";

export default () => (
  <Frame name="content" width={480}>
    <div className="">
      <Card variant="reply" className="border border-border px-4 gap-3!">
        <strong className="text-body leading-5 font-semibold">Personal</strong>
        <div className="text-meta leading-4 text-text-secondary">jordan@example.com · Connected</div>
      </Card>
    </div>
  </Frame>
);
