import { Frame } from "adg";
import { SearchInput } from "@/components/kit";
import { searchInputExample } from "../fixtures/inputs";

export default () => (
  <Frame name="default" width={240}>
    <SearchInput placeholder={searchInputExample.placeholder} readOnly />
  </Frame>
);
