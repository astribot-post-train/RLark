import { bilingual } from "../i18n.js";

// The S1U vendor's status codes (12… power and hardware, 13… driver; the third digit 1 warning, 2 error) as its SDK's
// core/astribot_api/error_mapping.yaml says them, the level dropped; the Info ones are left out. The regular families
// (EtherCAT boards, motors, joints) are generated below; update both from that file when the vendor changes it.
const codes: Record<string, string> = {
  12200000: "PMU Board Cell Temperature Too High",
  12200100: "PMU board emergency stop status",
  12201000: "PMU board cell failure",
  12202000: "PMU board charging MOS fault",
  12203000: "PMU board discharging MOS fault",
  12204000: "PMU board internal water ingress, protection activated",
  12205000: "PMU board disconnection",
  12206000: "PMU board voltage discrepancy fault",
  12207000: "PMU board secondary overvoltage",
  12208000: "PMU board 48V output status",
  12209000: "PMU board 48V output overcurrent",
  12250000: "IMU connection failure",
  12280000: "EtherCAT command update timeout",
  12290000: "485 communication abnormal",
  13150002:
    "Left gripper desired closing displacement exceeded limit (clamped)",
  13150012: "Left gripper desired torque exceeds limit (clamped)",
  13150020: "Left gripper desired velocity exceeds limit (clamped)",
  13160002:
    "Right gripper desired closing displacement exceeded limit (clamped)",
  13160012: "Right gripper desired torque exceeds limit (clamped)",
  13160020: "Right gripper desired velocity exceeds limit (clamped)",
  13170015: "DSC exceeds the safety range on longitudinal axis",
  13170017: "Low controller frequency detected.",
  13250003:
    "Left gripper desired closing displacement exceeds limit (not clamped)",
  13250004: "Left Gripper closure displacement (joint side) exceeded limit",
  13250005: "Left Gripper closure displacement (motor side) exceeded limit",
  13250006:
    "Left gripper desired closure displacement and feedback closure displacement (joint side) mismatch exceed limit.",
  13250007:
    "Left gripper joint 0 desired angle and feedback angle (motor side) mismatch exceed limit.",
  13250008: "Left gripper desired velocity exceeds limit (not clamped)",
  13250009: "Left gripper desired velocity is inf or nan",
  13250010: "Left gripper velocity (joint side) exceeds limit",
  13250011: "Left gripper velocity (motor side) exceeds limit",
  13250013: "Left gripper torque exceeds limit",
  13250014: "Left gripper external force exceeds safety limit",
  13250025: "Left gripper acceleration (joint side) exceeds limit",
  13250026:
    "Left gripper desired closing displacement has excessive sudden change",
  13250027:
    "Left gripper closing displacement significantly deviates from the original desired value",
  13260003:
    "Right gripper desired closing displacement exceeds limit (not clamped)",
  13260004: "Right Gripper closure displacement (joint side) exceeded limit",
  13260005: "Right Gripper closure displacement (motor side) exceeded limit",
  13260006:
    "Right gripper desired closure displacement and feedback closure displacement (joint side) mismatch exceed limit.",
  13260007:
    "Left gripper joint 1 desired angle and feedback angle (motor side) mismatch exceed limit.",
  13260008: "Right gripper desired velocity exceeds limit (not clamped)",
  13260009: "Right gripper desired velocity is inf or nan",
  13260010: "Right gripper velocity (joint side) exceeds limit",
  13260011: "Right gripper velocity (motor side) exceeds limit",
  13260013: "Right gripper torque exceeds limit",
  13260014: "Right gripper external force exceeds safety limit",
  13260021: "Manual dragging speed exceeds the limit",
  13260025: "Right gripper acceleration (joint side) exceeds limit",
  13260026:
    "Right gripper desired closing displacement has excessive sudden change",
  13260027:
    "Right gripper closing displacement significantly deviates from the original desired value",
  13270016: "DSC exceeds the safety range on longitudinal axis",
  13270018: "Chassis pitch angle exceeds safety limit",
  13270019: "DSC exceeds the safety range on longitudinal lateral axis.",
  13270023: "Low controller frequency detected for multiple times.",
  14100001: "Camera awaiting startup.",
  14120001: "head_rgbd camera is disconnected",
  14120002: "head_stereo camera is disconnected",
  14120003: "left_wrist_rgbd camera is disconnected",
  14120004: "right_wrist_rgbd camera is disconnected",
  14120005: "torso_rgbd camera is disconnected",
  14200002: "Robot is powered off; power on robot and restart camera.",
  14200003: "Camera startup failed.",
  15100001: "Waiting for VR device connection",
  15100002: "Waiting for VR data input",
  15100003: "VR driver error",
  15100004: "VR data forwarding failed",
  15100005: "VR driver no data",
  15100006: "VR driver detects only one controller",
  15100007: "VR driver detects hand gestures",
  15100008: "VR headset battery below 10%",
  15110007: "Teleoperation driver initializing",
  15120001: "Waiting for camera data",
  15120002: "Waiting for robot data",
  15200009: "VR headset battery below 5%",
  15210001: "Can not detect VR Joystick",
  15210002: "VR controller data delay",
  15210003: "Robot left-hand tracking distance too large",
  15210005: "Robot right-hand tracking distance too large",
  15210006: "Robot driver disabled",
  15210008: "Robot not calibrated in Home Pose",
  15210009: "Robot right-hand acceleration too high",
  15210010: "Robot left-hand acceleration too high",
  15210011: "Robot torso acceleration too high",
  15210012: "Robot DSCexceeds teleoperation safety threshold",
  15210013: "Teleoperation lacks control authority",
  15210014: "VR controller data missing",
  15220004: "Recorded data missing",
  15220005: "Data-saving driver HDF5 conversion service lost",
  16100000: "Robot inverse kinematics has no solution",
  16200000:
    "Returning from the current position to the home pose will cause a collision.",
  18200001: "Compressed package unreadable.",
  18200002: "Failed to power off",
  18200003: "Remaining memory less than 10G",
  18200004: "Upgrade file error",
  18200005: "Failed to backup current version",
  18200006: "Failed to move file",
  18200007: "Project compilation failed",
  18200008: "Security verification failed",
  18220000: "Embedded OTA upgrade failed.",
};

const pad = (n: number) => String(n).padStart(2, "0");
for (let board = 1; board <= 3; board++) {
  for (let can = 0; can <= 8; can++) codes[`122${board}0${can}00`] = `EtherCAT board ${board} CAN${can} fault`;
  for (let encoder = 0; encoder <= 7; encoder++) codes[`122${board}1${encoder}00`] = `EtherCAT board ${board} encoder ${encoder} fault`;
  codes[`122${board}2000`] = `EtherCAT board ${board} overcurrent`;
  codes[`122${board}3000`] = `EtherCAT board ${board} power enabled`;
  codes[`122${board}4000`] = `EtherCAT board ${board} Ecat status fault`;
}
// The vendor's file says overvoltage for both 12240… and 12241….
["overvoltage", "overvoltage", "overcurrent", "overtemperature", "undervoltage"].forEach((kind, family) => {
  for (let motor = 0; motor < 28; motor++) codes[`1224${family}${pad(motor)}0`] = `motor ${pad(motor)} ${kind}`;
});

// Per-joint codes 13<level><part><joint>0<kind>; "#" is the joint's number.
const jointKinds: Record<string, string> = {
  "102": "joint # desired angle exceeded limit (clamped)",
  "112": "joint # desired torque exceeds limit (clamped)",
  "120": "joint # desired velocity exceeds limit (clamped)",
  "201": "joint # motor and joint angles mismatch exceeded limit",
  "203": "joint # desired angle exceeded limit (not clamped)",
  "204": "# joint angle (joint side) exceeded limit",
  "205": "# joint angle (motor side) exceeded limit",
  "206": "joint # desired angle and feedback angle (joint side) mismatch exceed limit.",
  "207": "joint # desired angle and feedback angle (motor side) mismatch exceed limit.",
  "208": "joint # desired velocity exceeds limit (not clamped)",
  "209": "joint # desired velocity is inf or nan",
  "210": "joint # velocity (joint side) exceeds limit",
  "211": "joint # velocity (motor side) exceeds limit",
  "213": "joint # torque exceeds limit",
  "214": "joint # external force exceeds safety limit",
  "224": "joint # motor and joint velocities mismatch exceeded limit",
  "225": "joint # acceleration (joint side) exceeds limit",
  "226": "joint # desired angle has excessive sudden change",
  "227": "joint # angle significantly deviates from the original desired value",
};
const chassisKinds = ["112", "120", "208", "209", "210", "211", "213", "214", "225", "226", "227"];
const parts: [string, number][] = [["Chassis", 3], ["Head", 2], ["Torso", 4], ["Left arm", 7], ["Right arm", 7]];
parts.forEach(([part, joints], index) => {
  for (let joint = 0; joint < joints; joint++) {
    for (const [kind, text] of Object.entries(jointKinds)) {
      if (index === 0 && !chassisKinds.includes(kind)) continue;
      // The vendor capitalises "Arm" in the joint-angle limits and says displacement for the chassis.
      const name = kind === "204" || kind === "205" ? part.replace(" arm", " Arm") : part;
      const said = text.replace("#", String(joint));
      codes[`13${kind[0]}${index}${joint}0${kind.slice(1)}`] = `${name} ${index === 0 ? said.replace("angle", "displacement") : said}`;
    }
  }
});
for (let motor = 0; motor <= 3; motor++) codes[`1320${motor}022`] = `Chassis motor ${motor} intial velocity or torque is exceeded limit`;
// Head joint 1 has its torque limit at the warning level only.
delete codes["13211013"];
codes["13111013"] = "Head joint 1 torque exceeds limit";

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
  const text = codes[code];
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
