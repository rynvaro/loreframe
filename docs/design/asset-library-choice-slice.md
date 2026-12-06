# Grounded choice and contextual picker slice of #68

Ordinary Creator answers can add `assetChoices`, each a bounded catalog ID, label, style and controlled image URL. Only the last successful `search_assets` result in the completed answer's actual tool transcript supplies cards. A final failed/empty search returns no cards. The host rechecks visibility and never parses model-written image references. There is no standalone catalogue duplication.

Clicking a card starts a fresh turn with the creator's original brief and a `selection` of kind `catalog_asset`, its exact `id`, and `answerRunId` from that completed answer. The host binds the offer to the same live Creator session, answer and saved base revision. It rejects unoffered or cross-session choices and checks the current saved head and catalog visibility before admitting the next Run. Retained answer replay reproduces the same cards within the ordinary session budget. A saved proposal still replays idempotently through the existing durable work contract.

The chosen image must be used in a changed visual binding of its role (scene background, object or avatar); a proposal that only declares it unused or substitutes another image in that role is rejected. Other role changes still follow ordinary validation. There is no implicit proposal approval or changed saved head.

`WorkAssetPicker`, `CreatorAssetChoiceCards`, `AssetUpload` and `AssetGeneration` are reusable components. The contextual picker reuses library cards and authorized scope/search, including role/category/style, and verifies an exact item for preview before handing its ID to the host. Before creation it only offers System/Shared; there is no placeholder story. The card component emits an explicit selection event, not an implicit send. The host can use `freezeCreatorAssetChoice` to freeze the exact second turn. #63 mounts these components in the new Studio; legacy Studio is unchanged.

## Verification

Deterministic coverage checks answer and durable replay, stale revision, foreign session, unoffered ID, attempted substitution, missing matches, private scope, and actual selected-ID proposal playback through the existing app. Tests use synthetic images and a local scripted provider, not model quality evidence.

For a configured live model, use your existing local `LLM_BASE_URL`, `LLM_MODEL` and `LLM_API_KEY` environment variables (do not commit or share the key):

```sh
LOREFRAME_LIVE_ASSET_CHOICES=1 go test ./internal/agent -run '^TestLiveAssetChoiceAndVector$' -count=1 -v
```

The opt-in test makes one SVG generation request and two ordinary Creator turns on a disposable work/catalog. It checks a genuine registered SVG and mark, real available candidates, the exact chosen scene background in a validated proposal, and an unchanged saved head. It emits stable asset and revision identifiers on success and does not log prompts, provider responses or credentials.
