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
    <select aria-label={label} value={picked?.time ?? ""} onChange={(event) => onPick(event.target.value)}>
      <option value="">
        {bilingual(zh)("最新", "Latest")} {clock.format(samples.at(-1)!.time)}
      </option>
      {samples.map(({ time }) => (
        <option key={time} value={time}>
          {clock.format(time)}
        </option>
      ))}
    </select>
  );
}
