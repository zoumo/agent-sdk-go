package eventenvelope

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
)

// CopyInteractionRequested copies a live request event without changing the Go
// types of the native metadata and schema values.
func CopyInteractionRequested(event agent.Event) agent.Event {
	payload := event.Payload.(agent.InteractionRequestedPayload)
	payload.Request.Options = slices.Clone(payload.Request.Options)
	payload.Request.Content = slices.Clone(payload.Request.Content)
	for index, block := range payload.Request.Content {
		payload.Request.Content[index] = CopyContentBlock(block)
	}
	payload.Request.RequestedSchema = copyObject(payload.Request.RequestedSchema)
	event.Payload = payload
	event.Meta = copyObject(event.Meta)
	if event.Native != nil {
		event.Native = new(*event.Native)
		event.Native.Raw = slices.Clone(event.Native.Raw)
	}
	return event
}

// Adapter request schemas and metadata use JSON containers and raw fragments.
func copyObject(source map[string]any) map[string]any {
	copied := maps.Clone(source)
	for key, value := range source {
		copied[key] = copyJSONValue(value)
	}
	return copied
}

func copyJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return copyObject(value)
	case []any:
		copied := slices.Clone(value)
		for index, item := range value {
			copied[index] = copyJSONValue(item)
		}
		return copied
	case json.RawMessage:
		return slices.Clone(value)
	default:
		return value
	}
}

// CopyContentBlock isolates retained content from event consumers.
func CopyContentBlock(block agent.ContentBlock) agent.ContentBlock {
	switch {
	case block.Text != nil:
		block.Text = new(*block.Text)
		block.Text.Annotations = copyAnnotations(block.Text.Annotations)
	case block.Image != nil:
		block.Image = new(*block.Image)
		block.Image.URI = copyOptional(block.Image.URI)
		block.Image.Annotations = copyAnnotations(block.Image.Annotations)
	case block.Audio != nil:
		block.Audio = new(*block.Audio)
		block.Audio.Annotations = copyAnnotations(block.Audio.Annotations)
	case block.EmbeddedResource != nil:
		block.EmbeddedResource = new(*block.EmbeddedResource)
		resource := &block.EmbeddedResource.Resource
		resource.MIMEType = copyOptional(resource.MIMEType)
		resource.Text = copyOptional(resource.Text)
		resource.Blob = copyOptional(resource.Blob)
		block.EmbeddedResource.Annotations = copyAnnotations(block.EmbeddedResource.Annotations)
	case block.ResourceLink != nil:
		block.ResourceLink = new(*block.ResourceLink)
		link := block.ResourceLink
		link.MIMEType = copyOptional(link.MIMEType)
		link.Title = copyOptional(link.Title)
		link.Description = copyOptional(link.Description)
		link.Size = copyOptional(link.Size)
		link.Icons = slices.Clone(link.Icons)
		for index, icon := range link.Icons {
			icon.MIMEType = copyOptional(icon.MIMEType)
			icon.Sizes = slices.Clone(icon.Sizes)
			icon.Theme = copyOptional(icon.Theme)
			link.Icons[index] = icon
		}
		link.Annotations = copyAnnotations(link.Annotations)
	}
	return block
}

func copyAnnotations(source *agent.Annotations) *agent.Annotations {
	if source == nil {
		return nil
	}
	return &agent.Annotations{
		Audience:     slices.Clone(source.Audience),
		Priority:     copyOptional(source.Priority),
		LastModified: copyOptional(source.LastModified),
	}
}

func copyOptional[T any](source *T) *T {
	if source == nil {
		return nil
	}
	return new(*source)
}
