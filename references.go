package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/electrikmilk/args-parser"
	"howett.net/plist"
)

// extractedReference holds the state for a single extracted reference.
type extractedReference struct {
	action     string
	identifier string
	index      int
	value      any
}

// extractedReferences holds references extracted from a workflow.
var extractedReferences []extractedReference

// references holds parsed references.
var references = make(map[string]map[string]any)

// extractReferences extracts input references from a workflow with unique identifiers and outputs reference syntax.
func extractReferences(b []byte) {
	var _, marshalIndexedErr = plist.Unmarshal(b, &shortcut)
	handle(marshalIndexedErr)

	for i, action := range shortcut.WFWorkflowActions {
		if len(action.WFWorkflowActionParameters) == 0 {
			continue
		}
		extractParameterReferences(i, action.WFWorkflowActionIdentifier, action.WFWorkflowActionParameters)
	}

	if args.Using("debug") {
		fmt.Println(ansi("Extracted References:\n", green, bold))
	}
	for _, ref := range extractedReferences {
		printReference(&ref)
	}
}

// extractParameterReferences extracts references from a workflow action parameter.
func extractParameterReferences(index int, identifier string, params map[string]interface{}) {
	for _, value := range params {
		var ref = extractedReference{
			action: identifier,
			index:  index + 1,
		}
		var valueMap, isMap = value.(map[string]interface{})
		if !isMap {
			continue
		}
		if valueMap["fileLocation"] != nil {
			ref.value = extractFileReference(&ref, valueMap)
		}
		if valueMap["persistentIdentifier"] != nil {
			ref.value = extractMediaReference(&ref, valueMap)
		}
		if valueMap["CustomOutputName"] != nil {
			ref.identifier = valueMap["CustomOutputName"].(string)
		}
		if isHomeReference(valueMap) {
			ref.identifier, ref.value = homeReference(index, params, valueMap)
		}

		sanitizeIdentifier(&ref.identifier)

		if skipDuplicateReference(ref) || ref.value == nil {
			continue
		}

		extractedReferences = append(extractedReferences, ref)
	}
	return
}

func skipDuplicateReference(ref extractedReference) bool {
	for _, existingRef := range extractedReferences {
		if existingRef.identifier == ref.identifier {
			return true
		}
	}
	return false
}

type WFFile struct {
	Filename     string       `json:"filename,omitempty" plist:"filename,omitempty"`
	DisplayName  string       `json:"displayName,omitempty" plist:"displayName,omitempty"`
	FileLocation FileLocation `json:"fileLocation,omitempty" plist:"fileLocation,omitempty"`
}

type FileLocation struct {
	WFFileLocationType   string
	CrossDeviceItemID    string `json:"crossDeviceItemID,omitempty" plist:"crossDeviceItemID,omitempty"`
	FileProviderDomainID string `json:"fileProviderDomainID" plist:"fileProviderDomainID"`
	RelativeSubpath      string `json:"relativeSubpath" plist:"relativeSubpath"`
}

// extractFileReference extracts a file reference from a workflow action parameter.
func extractFileReference(ref *extractedReference, values map[string]interface{}) (file WFFile) {
	mapToStruct(values, &file)
	ref.identifier = file.DisplayName
	return
}

type WFMediaItem struct {
	PersistentIdentifier uint64 `json:"persistentIdentifier" plist:"persistentIdentifier"`
	ItemName             string `json:"itemName" plist:"itemName"`
	Type                 string `json:"type" plist:"type"`
}

// extractMediaReference extracts a media reference from a workflow action parameter.
func extractMediaReference(ref *extractedReference, values map[string]interface{}) (media WFMediaItem) {
	mapToStruct(values, &media)
	ref.identifier = media.ItemName
	return
}

// homeReferenceKinds names the HomeKit object each home parameter holds, for the name of its reference.
var homeReferenceKinds = map[string]string{
	"HomeService":        "Service",
	"HomeCharacteristic": "Characteristic",
}

func isHomeReference(value map[string]any) bool {
	for key := range homeReferenceKinds {
		if value[key] != nil {
			return true
		}
	}
	return false
}

// homeReference is a HomeKit service or characteristic, such as a sensor and the temperature it reads. Shortcuts
// stores it as binary data that only the home it came from can resolve, so it cannot be written by hand.
func homeReference(index int, params map[string]any, value map[string]any) (identifier string, encoded any) {
	var kind string
	for objectKey, objectKind := range homeReferenceKinds {
		if value[objectKey] != nil {
			kind = objectKind
		}
	}

	identifier = fmt.Sprintf("Home%s%d", kind, index+1)
	if outputName, hasOutputName := params["CustomOutputName"].(string); hasOutputName && outputName != "" {
		identifier = outputName + " " + kind
	}

	return identifier, encodeReferenceData(value)
}

// decompHomeReference declares a home parameter value of action as a reference and returns its name.
func decompHomeReference(action *ShortcutAction, value map[string]any) string {
	var ref = extractedReference{action: action.WFWorkflowActionIdentifier, index: actionIndex + 1}
	ref.identifier, ref.value = homeReference(actionIndex, action.WFWorkflowActionParameters, value)
	sanitizeIdentifier(&ref.identifier)

	var hash = makeReferenceHash(&ref)
	for references[ref.identifier] != nil && decompReferenceHashes[ref.identifier] != hash {
		ref.identifier += "_"
	}
	if references[ref.identifier] == nil {
		references[ref.identifier] = map[string]any{}
		decompReferenceHashes[ref.identifier] = hash
		popLine(strings.TrimSuffix(makeRefCode(&ref), "\n"))
	}

	return ref.identifier
}

// decompReferenceHashes lets two actions that read the same home object share its reference when decompiling.
var decompReferenceHashes = make(map[string]string)

// referenceDataKey marks binary data in a reference, which JSON would otherwise turn into text.
const referenceDataKey = "cherriData"

func encodeReferenceData(value any) any {
	switch typed := value.(type) {
	case []byte:
		return map[string]any{referenceDataKey: base64.StdEncoding.EncodeToString(typed)}
	case map[string]any:
		var encoded = make(map[string]any, len(typed))
		for key, item := range typed {
			encoded[key] = encodeReferenceData(item)
		}
		return encoded
	case []any:
		var encoded = make([]any, len(typed))
		for i, item := range typed {
			encoded[i] = encodeReferenceData(item)
		}
		return encoded
	default:
		return value
	}
}

func decodeReferenceData(value any) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		if data, isData := typed[referenceDataKey].(string); isData && len(typed) == 1 {
			return base64.StdEncoding.DecodeString(data)
		}
		for key, item := range typed {
			var decoded, err = decodeReferenceData(item)
			if err != nil {
				return nil, err
			}
			typed[key] = decoded
		}
	case []any:
		for i, item := range typed {
			var decoded, err = decodeReferenceData(item)
			if err != nil {
				return nil, err
			}
			typed[i] = decoded
		}
	}
	return value, nil
}

// makeReferenceHash returns a unique hash for a reference.
func makeReferenceHash(ref *extractedReference) string {
	var jsonBytes, marshalErr = json.Marshal(ref.value)
	handle(marshalErr)

	return base64.StdEncoding.EncodeToString(jsonBytes)
}

// decodeReferenceHash decodes a reference hash into a map to later insert into a Shortcut action parameter.
func decodeReferenceHash(hash string) (ref map[string]any, err error) {
	ref = make(map[string]any)
	var decodedBytes, decodeErr = base64.StdEncoding.DecodeString(hash)
	if decodeErr != nil {
		return nil, fmt.Errorf("could not decode hashed JSON: %s", decodeErr)
	}

	var unmarshalErr = json.Unmarshal(decodedBytes, &ref)
	if unmarshalErr != nil {
		return nil, fmt.Errorf("could not unmarshal decoded JSON: %s", unmarshalErr)
	}

	if _, decodeDataErr := decodeReferenceData(ref); decodeDataErr != nil {
		return nil, fmt.Errorf("could not decode data: %s", decodeDataErr)
	}

	return ref, nil
}

// makeRefCode returns the reference in Cherri reference syntax.
func makeRefCode(ref *extractedReference) string {
	return fmt.Sprintf("#ref %s %s\n", ref.identifier, makeReferenceHash(ref))
}

// printReference prints a reference to stdout.
func printReference(ref *extractedReference) {
	if args.Using("debug") {
		fmt.Println(ansi(fmt.Sprintf("%s (Action %d, %s)\n", ref.identifier, ref.index, ref.action), bold))
	}

	fmt.Println(makeRefCode(ref))

	if args.Using("debug") {
		fmt.Println(ansi(fmt.Sprintf("Encodes: %v\n", ref.value), red))
		fmt.Println(ansi("---\n", dim))
	}
}
