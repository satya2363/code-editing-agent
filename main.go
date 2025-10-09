// Package main implements a chat agent that interacts with Claude AI using the Anthropic API
package main

import (
	"fmt"
	"os"
	"bufio"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	// Anthropic's Go SDK for Claude API integration
	"github.com/anthropics/anthropic-sdk-go"
	"github.com/invopop/jsonschema"
)

func main() {
	// Create a new Anthropic client using API key from ANTHROPIC_API_KEY environment variable
	client := anthropic.NewClient()
	
	// Set up scanner to read user input from standard input
	scanner := bufio.NewScanner(os.Stdin)
	
	// Create a function that reads user input and returns (message, success)
	// Returns empty string and false if input ends (e.g., on Ctrl+D)
	getUserMessage := func() (string,bool) {
		if !scanner.Scan() {
			return "", false
		}
		return scanner.Text(), true	
	}
	
	// Initialize empty list of tools that can be used by the agent
	tools := []ToolDefinition{ReadFileDefinition,ListFilesDefinition,EditFileDefinition}
	agent := NewAgent(&client, getUserMessage,tools)
	err := agent.Run(context.TODO())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error running agent: %v\n", err.Error())
		os.Exit(1)
	}
}

// Agent represents the chat agent, holding the Claude client, user input function, and available tools
type Agent struct {
	client 	   *anthropic.Client
	getUserMessage	func() (string, bool)
	tools []ToolDefinition
}

// NewAgent constructs a new Agent with the given components
// Parameters:
//   - client: Anthropic API client for communicating with Claude
//   - getUserMessage: Function that returns (user_input, success) for getting user messages
//   - tools: List of tools that the agent can use
func NewAgent(
	client *anthropic.Client,
	getUserMessage func() (string,bool),
	tools []ToolDefinition,
	) *Agent {
		return &Agent{
			client:         client,
			getUserMessage: getUserMessage,
			tools:          tools,	
	}
}

// Run starts the main chat loop for the agent
// It maintains a conversation history, sends messages to Claude, and prints responses
func (a *Agent) Run(ctx context.Context) error {
	// Initialize empty conversation history
	conversation := []anthropic.MessageParam{}
	fmt.Println("Chat with Claude. Type 'ctrl+c to quit'")

	readUserInput := true
	for {
		if readUserInput {
		fmt.Print("\u001b[94mYou\u001b[0m: ")
		userInput, ok := a.getUserMessage()
		if !ok {
			break
		}

		userMessage :=	 anthropic.NewUserMessage(anthropic.NewTextBlock(userInput))
		conversation = append(conversation,userMessage)
		}

		message,err := a.runInterface(ctx,conversation)
		if err != nil {
			return err
		}

		conversation = append(conversation,message.ToParam())

		toolResults := []anthropic.ContentBlockParamUnion{}
		for _, content := range message.Content {
			switch content.Type {
				case "text":
					fmt.Printf("\u001b[93mClaude\u001b[0m: %s\n", content.Text)
				case "tool_use":
					result := a.executeTool(content.ID,content.Name, content.Input)
					toolResults = append(toolResults,result)	
			}
		}

		if len(toolResults) == 0{
			readUserInput = true
			continue
		}
		readUserInput = false
		conversation = append(conversation,anthropic.NewUserMessage(toolResults...))
	}
	return nil
}

func (a *Agent) executeTool(id, name string, input json.RawMessage) anthropic.ContentBlockParamUnion {
	var toolDef ToolDefinition
	var found bool
	for _,tool := range a.tools {
		if tool.Name == name {
			toolDef = tool
			found = true
			break
		}
	}
	if !found {
		return anthropic.NewToolResultBlock(id,"tool not found",true)
	}
	fmt.Printf("\u001b[92mtool\u001b[0m: %s(%s)\n", name, string(input))
	response, err := toolDef.Function(input)
	if err != nil	{
		return anthropic.NewToolResultBlock(id,err.Error(),true)
	}
	return anthropic.NewToolResultBlock(id,response,false)
}


// runInterface handles the communication with Claude API
// It prepares tool definitions and sends the conversation to get Claude's response
func (a *Agent) runInterface(ctx context.Context, conversation []anthropic.MessageParam) (*anthropic.Message, error) {
	// Initialize tool definitions for Claude (work in progress)
	var anthropicTools []anthropic.ToolUnionParam
	for _, tool := range a.tools {
		anthropicTools = append(anthropicTools, anthropic.ToolUnionParam{
			OfTool: &anthropic.ToolParam{
				Name:        tool.Name,
				Description: anthropic.String(tool.Description),
				InputSchema: tool.InputSchema,
			},
		})
	}

	message, err := a.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     anthropic.ModelClaude3_7SonnetLatest,
		MaxTokens: int64(1024),
		Messages:  conversation,
		Tools:     anthropicTools,
	})
	return message, err
}

// ToolDefinition represents a tool that can be used by the agent
// Tools are functions that Claude can call to perform actions
type ToolDefinition struct {
	Name 	     string                                    // Name of the tool
	Description  string                                    // Description of what the tool does
	InputSchema  anthropic.ToolInputSchemaParam                 // JSON schema for the tool's input parameters
	Function     func(input json.RawMessage)(string, error) // Function to execute when tool is called
}

//Read File tool definition
var ReadFileDefinition = ToolDefinition{
	Name:        "read_file",
	Description: "Reads the contents of a relative file path. Use this when you want to see what's inside a file. Do not use this with directory names",
	InputSchema: ReadFileInputSchema,
	Function:    ReadFile,
}

//Read File Input
type ReadFileInput struct {
	Path string `json:"path" jsonschema_description:"Relative path to the file to read"`
}
var ReadFileInputSchema = GenerateSchema[ReadFileInput]()

func ReadFile(input json.RawMessage) (string, error) {
	var readFileInput ReadFileInput
	err := json.Unmarshal(input, &readFileInput)
	if err != nil {
		panic(err)
	}
	content,err := os.ReadFile(readFileInput.Path)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

func GenerateSchema[T any]() anthropic.ToolInputSchemaParam {	
	reflector := jsonschema.Reflector{
		AllowAdditionalProperties: false,
		DoNotReference:           true,
	}
	var v T
	schema := reflector.Reflect(v)

	return anthropic.ToolInputSchemaParam{	
		Properties: schema.Properties,
	}
}

var ListFilesDefinition = ToolDefinition{
	Name: 	  "list_files",
	Description: "Lists files and directories in a given path. If no path is provided, list files in the current directory.",
	InputSchema: ListFilesInputSchema,
	Function:	ListFiles,
}

type ListFilesInput struct {
	path string `json:"path" jsonschema_description:"Relative path to list files from. If empty, lists files in the current directory"`
}

var ListFilesInputSchema = GenerateSchema[ListFilesInput]()

func ListFiles(input json.RawMessage) (string, error) {
	listFilesInput := ListFilesInput{}
	err := json.Unmarshal(input, &listFilesInput)
	if err !=nil {
		 panic(err)
	} 

	dir := "."
	if listFilesInput.path != "" {
		dir = listFilesInput.path	
	}

	var files []string
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err!=nil{
			return err
		}

		relPath, err := filepath.Rel(dir,path)
		if err!=nil{
			return err
		}

		if relPath != "." {
			if info.IsDir() {
				files = append(files, relPath+"/")			
		} else {
				files = append(files, relPath)
			}
		}
		return nil
	})

	if err !=nil {
		return "", err
	}

	result, err := json.Marshal(files)
	if err != nil {
		return "", err
	}

	return string(result), nil
}

var EditFileDefinition = ToolDefinition{
	Name: "edit_file",
	Description: `Make edits to a text file.

	Replaces 'old_str' with 'new_Str' in the given file. 'old_str' and 'new_str' MUST be different from each other.

	If the file specified with path doesn't exist, it will be created.
	`,
	InputSchema: EditFileInputSchema,
	Function: 	 EditFile,
}

type EditFileInput struct {
	Path   string 	`json:"path" jsonschema_description:"The path to the file"`
	OldStr string `json:"old_str" jsonschema_description:"Text to search for - must match exactly and must only have one match exactly"`
	NewStr string `json:"new_str" jsonschema_description:"Text to replace the old text with"`
}

var EditFileInputSchema = GenerateSchema[EditFileInput]()

func EditFile(input json.RawMessage) (string, error) {
	editFileInput := EditFileInput{}
	err := json.Unmarshal(input, &editFileInput)
	if err != nil {
		return "", err
	}

	if editFileInput.Path == "" || editFileInput.OldStr == editFileInput.NewStr {
		return "", fmt.Errorf("invalid input parameters")
	}

	content, err := os.ReadFile(editFileInput.Path)
	if err != nil {
		if os.IsNotExist(err) && editFileInput.OldStr == "" {
			return createNewFile(editFileInput.Path, editFileInput.NewStr)
		}
		return "",err
	}
	oldContent := string(content)
	newContent := strings.Replace(oldContent, editFileInput.OldStr, editFileInput.NewStr, -1)

	if oldContent == newContent && editFileInput.OldStr != ""{
		return "", fmt.Errorf("old_str not found in a file")	
	}

	err = os.WriteFile(editFileInput.Path, []byte(newContent), 0644)
	if err!= nil {
		return "", err
	}
	return "OK", nil
}

func createNewFile(filePath, content string) (string, error) {
	dir := filepath.Dir(filePath)
	if dir != "." {
		err := os.MkdirAll(dir, 0755)
		if err != nil {
			return "", fmt.Errorf("failed to create directory: %w", err)
		}
	}
	err := os.WriteFile(filePath, []byte(content), 0644)
	if err != nil {
		return "",fmt.Errorf("failed to create file: %w", err)
	}

	return fmt.Sprintf("Successfully created file %s", filePath), nil
}

