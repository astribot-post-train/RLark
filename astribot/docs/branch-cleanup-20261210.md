# charlesliangcai branch cleanup 2026-12-10

This record captures remote `charlesliangcai/*` branch names and commits observed before cleanup. The integration branch, including the accepted code-layout merge, advanced `astribot/main` before branch removal. Branches with uncommitted worktrees remain protected.

| Branch | Commit before cleanup |
| --- | --- |
| `charlesliangcai/code-layout` | `1d95b839f67db499078af0efca44a15024a8b8ac` |
| `charlesliangcai/feat-single-immutable-rlark` | `80b1e772c6dfd80aed8c4b9f35e2b64bea23a255` |
| `charlesliangcai/fix-admin-stations-html` | `ed991bc3b80155307ba3e3583ea1d7225452538b` |
| `charlesliangcai/fix-public-camera-frames` | `b3ef74ee663339c4529d4b8d76d0afd0fe57b2d2` |
| `charlesliangcai/fix-public-station-cards` | `3dfaaa35d5ac985ba2079bedb8174d32ced2502d` |
| `charlesliangcai/fleet-345-console-entry` | `63ad61bf39c0d76c05187bf4b1c757d3b682dc9b` |
| `charlesliangcai/integration` | `10f61c543199468595c0ec4fb0e62557ff0ed196` |
| `charlesliangcai/public-admin-station-actions` | `3dc1aa1befdcde1ff1e4a53e17d0a5b6ef1b5917` |
| `charlesliangcai/public-nav-internal-addresses` | `d8ac97fbfbeddc65ba859295677c5feb4882684e` |
| `charlesliangcai/public-nav-parity-443` | `c9e35e87ed547de0863579c3dd2de342a81ab9b8` |
| `charlesliangcai/public-readonly-nav-443` | `cb020030620c7c56f8ef0b5eed72b6941eb33b52` |
| `charlesliangcai/rlark-350-public-station-regression` | `aa3916ca8196e00182d51c3b585841e862fece70` |
| `charlesliangcai/rlark-358-integrated-restart-assertion` | `557206cd0e8278736e47a383020d051ffe622669` |
| `charlesliangcai/rlark-358-restart-swagger-web` | `7682feb288a351cbc5e1f46dc7c20c9039eee265` |
| `charlesliangcai/rlark-358-scan-ui-tests-docs` | `21c5e6ead8c93a78ab5b69f0a89c3811b4b53385` |
| `charlesliangcai/rlark-385-joint-preflight` | `f57baa7a6f752d7ae2d4889f1138b71332488052` |
| `charlesliangcai/rlark-385-public-jobs-iam` | `99087b8969a82bb04f148c6583913d18284e2e4c` |
| `charlesliangcai/rlark-admin-exact-entry-337` | `ca19447f26d56be66f8507dad99264fc97e8f0e5` |
| `charlesliangcai/rlark-c2-dual-listener` | `01fb5d6d4cc5804088d0cd2c1bd2886a6e0a80fe` |
| `charlesliangcai/rlark-c2-fresh-20261209` | `231f5a91e3a4375e6e5ddf8bf1a325fea836a653` |
| `charlesliangcai/rlark-internal-fleet-candidate` | `047f51d359387143e6861d6d60805a9ccd425416` |
| `charlesliangcai/rlark-public-job-summary` | `a9eeb9c53f815234eaf2390918e6c247a4a654c8` |
| `charlesliangcai/rlark-public-job-summary-regressions` | `ab6dd4e65ceec4443f96090f4d6f58a3b7ceb885` |
| `charlesliangcai/rlark-stations-guest-layout` | `cc7c099502805f12b426199e83bc1d74c31dd236` |
| `charlesliangcai/rlark-stations-guest-layout-release` | `9f0a2b8dbddb4b8b11c3ac862b324ffece08cf2c` |
| `charlesliangcai/rlark-web-prefix-layout-release` | `43ef1635dcc33a77fb446b69b53e9213c316e273` |
| `charlesliangcai/ui-isolated-candidate` | `63aeb3595c2444041aae4aad9698b5af06132cc6` |
| `charlesliangcai/web-prefix-rlark` | `9aea2f6baf416799c9bdef3c41dc0cf8cf554034` |

### Additional branches deleted at the owner’s direction

These seven branches were deleted after the owner confirmed their content had been handled or should be discarded.

| Branch | Commit before deletion | Reason |
| --- | --- | --- |
| `charlesliangcai/fleet-345-console-entry` | `63ad61bf39c0d76c05187bf4b1c757d3b682dc9b` | 内容已处理，按主人指示删除 |
| `charlesliangcai/rlark-admin-exact-entry-337` | `ca19447f26d56be66f8507dad99264fc97e8f0e5` | 内容已处理，按主人指示删除 |
| `charlesliangcai/rlark-350-public-station-regression` | `aa3916ca8196e00182d51c3b585841e862fece70` | 内容已处理，按主人指示删除 |
| `charlesliangcai/rlark-358-integrated-restart-assertion` | `557206cd0e8278736e47a383020d051ffe622669` | 内容已处理，按主人指示删除 |
| `charlesliangcai/rlark-358-restart-swagger-web` | `7682feb288a351cbc5e1f46dc7c20c9039eee265` | 内容已处理，按主人指示删除 |
| `charlesliangcai/rlark-358-scan-ui-tests-docs` | `21c5e6ead8c93a78ab5b69f0a89c3811b4b53385` | 内容已处理，按主人指示删除 |
| `charlesliangcai/rlark-c2-dual-listener` | `01fb5d6d4cc5804088d0cd2c1bd2886a6e0a80fe` | 内容已处理，按主人指示删除 |

### Preserved active branch

`charlesliangcai/rlark-robot-body-455-latest` remains active at `d52b23eeb08f3b03b13d7ab27fb73934462be37c`. Its remote branch, local branches `charlesliangcai/rlark-robot-body-455-latest` and `charlesliangcai/rlark-robot-body-455`, and worktree `/home/cailiang/orca/workspaces/RLark/rlark-robot-body-455` are preserved.
