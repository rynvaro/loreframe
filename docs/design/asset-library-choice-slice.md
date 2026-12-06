# Grounded choice and contextual picker slice of #68

Ordinary Creator answers can add `assetChoices`, each a bounded catalog ID, label, style and controlled image URL. Only the last successful `search_assets` result in the completed answer's actual tool transcript supplies cards. A final failed/empty search returns no cards. The host rechecks visibility and never parses model-written image references. There is no standalone catalogue duplication.

Clicking a card starts a fresh turn with the creator's original brief and a `selection` of kind `catalog_asset`, its exact `id`, and `answerRunId` from that completed answer. The host binds the offer to the same live Creator session, answer and saved base revision. It rejects unoffered or cross-session choices and checks the current saved head and catalog visibility before admitting the next Run. Retained answer replay reproduces the same cards within the ordinary session budget. A saved proposal still replays idempotently through the existing durable work contract.

The exact chosen catalog ID must participate in an affected visual resource of its role (scene background, image element or avatar). A new binding qualifies; an existing binding can also qualify when the resource is edited, such as adding a hotspot on the chosen background or adding a linked action that navigates into that scene. Declaring an unused reference, leaving an unrelated binding untouched or only using a substitute does not qualify. Independent edits may use other authorized images, including images of the same role; preview and approval determine whether the whole edit matches the brief. There is no implicit proposal approval or changed saved head.

`WorkAssetPicker`, `CreatorAssetChoiceCards`, `AssetUpload` and `AssetGeneration` are reusable components. The contextual picker reuses library cards and authorized scope/search, including role/category/style, and verifies an exact item for preview before handing its ID to the host. In a story it defaults to Available and can narrow to Story, Shared or System without changing the work or role. Before creation it only offers System/Shared; there is no placeholder story. The card component emits an explicit selection event, not an implicit send. The host can use `freezeCreatorAssetChoice` to freeze the exact second turn. #63 mounts these components in the new Studio; legacy Studio is unchanged.

## Verification

Deterministic coverage checks answer and durable replay, stale revision, foreign session, unoffered ID, attempted substitution, missing matches, private scope, and actual selected-ID proposal playback through the existing app. Tests use synthetic images and a local scripted provider, not model quality evidence.

For a configured live model, use your existing local `LLM_BASE_URL`, `LLM_MODEL` and `LLM_API_KEY` environment variables (do not commit or share the key):

```sh
LOREFRAME_LIVE_ASSET_CHOICES=1 go test ./internal/agent -run '^TestLiveAssetChoiceAndVector$' -count=1 -v
```

The opt-in test makes one SVG generation request and two ordinary Creator turns on a disposable work/catalog. It checks a genuine registered SVG and mark, real available candidates, the exact chosen scene background in a validated proposal, and an unchanged saved head. It emits stable asset and revision identifiers on success and does not log prompts, provider responses or credentials.
