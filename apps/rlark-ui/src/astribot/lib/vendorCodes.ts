import { bilingual } from "../i18n.js";
import { vendorCodeTexts } from "./vendorCodeTable.js";

// The common kinds in Chinese, the vendor's English otherwise.
const zhKinds: [RegExp, string][] = [
  [/^motor (\d+) undervoltage$/, "$1 号电机欠压"],
  [/^motor (\d+) overvoltage$/, "$1 号电机过压"],
  [/^motor (\d+) overcurrent$/, "$1 号电机过流"],
  [/^motor (\d+) overtemperature$/, "$1 号电机过温"],
  [/^EtherCAT board (\d+) CAN(\d+) fault$/, "EtherCAT $1 号板 CAN$2 故障"],
  [
    /^EtherCAT board (\d+) encoder (\d+) fault$/,
    "EtherCAT $1 号板编码器 $2 故障",
  ],
  [/^EtherCAT board (\d+) overcurrent$/, "EtherCAT $1 号板过流"],
  [/^Left [Aa]rm (?:joint )?(\d+) .*exceed.*$/, "左臂 $1 号关节超限"],
  [/^Right [Aa]rm (?:joint )?(\d+) .*exceed.*$/, "右臂 $1 号关节超限"],
  [/^Torso (?:joint )?(\d+) .*exceed.*$/, "躯干 $1 号关节超限"],
  [/^Head (?:joint )?(\d+) .*exceed.*$/, "头部 $1 号关节超限"],
];

// What a vendor code means, "12244050 5 号电机欠压"; the code alone when the vendor's file does not name it.
export function vendorCodeLabel(code: string, zh: boolean): string {
  const text = vendorCodeTexts[code];
  if (!text) return code;
  const kind = zh ? zhKinds.find(([pattern]) => pattern.test(text)) : undefined;
  return `${code} ${kind ? text.replace(kind[0], kind[1]).replace(/\b0(\d)/g, "$1") : text}`;
}

// Each code of a comma-separated list, said.
export function vendorCodesLabel(list: string, zh: boolean): string {
  return list
    .split(",")
    .map((code) => vendorCodeLabel(code.trim(), zh))
    .join(bilingual(zh)("、", ", "));
}
