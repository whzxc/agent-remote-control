import { Frame } from "adg";
import { RecordEmpty } from "@/components/ui/RecordDetail";

export default () => [
  <Frame name="detail" width={512}>
    <div>
      <section data-variant="record">Review changes</section>
      <p className="text-meta text-text-tertiary">Today</p>
    </div>
  </Frame>,
  <Frame name="empty" width={512}>
    <RecordEmpty>No coordination records</RecordEmpty>
  </Frame>,
];
