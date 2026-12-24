import { OptionSelect, type Option } from "../../components/OptionSelect";
import { bilingual } from "../../i18n";

/** Picks the sample whose readings are shown: one of the past, or "" for whichever is the latest. */
export function SampleTimeSelect({ label, samples, picked, clock, zh, onPick }: {
  label: string;
  samples: { time: number }[];
  picked?: { time: number };
  clock: Intl.DateTimeFormat;
  zh: boolean;
  onPick: (time: string) => void;
}) {
  return (
    <OptionSelect
      aria-label={label}
      value={picked ? String(picked.time) : ""}
      options={[
        ["", `${bilingual(zh)("最新", "Latest")} ${clock.format(samples.at(-1)!.time)}`],
        ...samples.map(({ time }): Option<string> => [String(time), clock.format(time)]),
      ]}
      onChange={onPick}
    />
  );
}
