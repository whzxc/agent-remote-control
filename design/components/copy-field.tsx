import { Frame } from "adg";
import { CopyField, PrivacyProvider } from "@/components/kit";
import { copyFieldExample } from "../fixtures/inputs";

export default () => (
  <Frame name="default" width={680}>
    <PrivacyProvider hidden={copyFieldExample.masked}>
      <CopyField value={copyFieldExample.value} label="Copy" />
    </PrivacyProvider>
  </Frame>
);
