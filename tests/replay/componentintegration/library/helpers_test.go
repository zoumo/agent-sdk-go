package library_test

import (
	"github.com/zoumo/agent-sdk-go/tests/replay/internal/replaylibrary"
)

const (
	libraryModuleSum = replaylibrary.LibraryModuleSum
)

var (
	isolateLibraryTest     = replaylibrary.IsolateLibraryTest
	workingDirectory       = replaylibrary.WorkingDirectory
	treeHashes             = replaylibrary.TreeHashes
	readFile               = replaylibrary.ReadFile
	writeFile              = replaylibrary.WriteFile
	writeLibraryPlan       = replaylibrary.WriteLibraryPlan
	runLibraryMock         = replaylibrary.RunLibraryMock
	newLibraryStreams      = replaylibrary.NewStreams
	readLibraryJSON        = replaylibrary.ReadLibraryJSON
	mainClientFrames       = replaylibrary.MainClientFrames
	clientFrames           = replaylibrary.ClientFrames
	newControlledInput     = replaylibrary.NewControlledInput
	cleanupMockRun         = replaylibrary.CleanupMockRun
	awaitFullConsumption   = replaylibrary.AwaitFullConsumption
	testContext            = replaylibrary.TestContext
	runLibraryRecord       = replaylibrary.RunLibraryRecord
	writeLibraryRecordPeer = replaylibrary.WriteLibraryRecordPeer
)

type (
	controlledInput = replaylibrary.ControlledInput
	testWriteCloser = replaylibrary.TestWriteCloser
)
